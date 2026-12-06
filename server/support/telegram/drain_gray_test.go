// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestDrainGrayAcceptedThenDisconnected(t *testing.T) {
	h := newHarness(t)
	entry := outbox{Key: "synthetic-delivery", ChatID: 10, Text: "fixture", Kind: "answer", State: "pending", NextAttemptAt: h.now}
	if err := h.db.Create(&entry).Error; err != nil {
		t.Fatal(err)
	}
	calls := 0
	var reserved bool
	h.client.http.Transport = testTransport(func(*http.Request) (*http.Response, error) {
		calls++
		var stored outbox
		if err := h.db.First(&stored, "key = ?", entry.Key).Error; err != nil {
			t.Fatal(err)
		}
		reserved = stored.State == "dispatching"
		return nil, errors.New("synthetic disconnect after acceptance")
	})
	if err := h.worker.flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.restart()
	h.now = h.now.Add(time.Hour)
	if err := h.worker.flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	var stored outbox
	if err := h.db.First(&stored, "key = ?", entry.Key).Error; err != nil {
		t.Fatal(err)
	}
	if !reserved || calls != 1 || stored.State != "delivery_unknown" {
		t.Fatal("unreserved or repeated ambiguous delivery")
	}
}

func TestDrainGrayOrphanReservationNeverEligibleForOldRunner(t *testing.T) {
	h := newHarness(t)
	entry := outbox{Key: "synthetic-crash", ChatID: 10, Kind: "notice", State: "dispatching", Attempts: 1}
	if err := h.db.Create(&entry).Error; err != nil {
		t.Fatal(err)
	}
	h.restart()
	if err := h.worker.flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	var stored outbox
	if err := h.db.First(&stored, "key = ?", entry.Key).Error; err != nil {
		t.Fatal(err)
	}
	if stored.State != "delivery_unknown" || len(h.attempts) != 0 {
		t.Fatal("orphan reservation not quarantined")
	}
}

func TestGrayOutboundPolicy(t *testing.T) {
	w := newHarness(t).worker
	w.cfg.GrayChatID = -42
	row := inbox{IsGroup: true, ChatID: -42, SenderID: 7}
	safe := "哪个客户端？哪个版本？"
	if w.safeAnswer(row, safe) != safe {
		t.Fatal("safe questions replaced")
	}
	if w.safeAnswer(inbox{IsGroup: true, ChatID: -43, SenderID: 7}, safe) == safe {
		t.Fatal("non-gray group policy changed")
	}
	if w.safeAnswer(inbox{ChatID: 7, SenderID: 7}, safe) == safe {
		t.Fatal("unrelated private policy changed")
	}
	for _, unsafe := range []string{"余额：128.4 U", "采购价格=1", "供应商：测试渠道", "站内用户 ID：312", "余额已增加 42", "你是笨蛋", "已发至私聊，请查收。", "I've sent you a DM.", "这笔请求已全额释放。", "The charge has been settled."} {
		if w.safeAnswer(row, unsafe) == unsafe {
			t.Fatal("unsafe output passed")
		}
	}
}

func TestGrayDrainGuardsLegacyQueuedModelText(t *testing.T) {
	h := newHarness(t)
	h.cfg.GrayChatID = -123
	h.restart()
	if err := h.db.Create(&group{ChatID: h.cfg.GrayChatID, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	entry := outbox{Key: "legacy-gray-answer", State: "pending", Kind: "answer", ChatID: h.cfg.GrayChatID, Text: graySent, NextAttemptAt: h.now}
	if err := h.db.Create(&entry).Error; err != nil {
		t.Fatal(err)
	}
	grayDrain(t, h)
	if len(h.sent) != 1 || h.sent[0].Text == graySent {
		t.Fatal("legacy queued answer forged a private delivery receipt")
	}
}
