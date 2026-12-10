package operating

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestOperatingWalletFundingAndReversal(t *testing.T) {
	p := wallet{}
	p.credit(500, decimal.NewFromInt(10), false)
	p.credit(500, decimal.Zero, true)
	initial := p.take(200)
	released := initial.part(50)
	p.restore(released)
	earned := initial.paid.Sub(released.paid)
	if earned.StringFixed(6) != "1.500000" || p.paid.StringFixed(6) != "8.500000" || p.gift.String() != "425" {
		t.Fatalf("incorrect paid and gift allocation: %s %s %s", earned, p.paid, p.gift)
	}
	used := p.take(1000)
	if used.paid.StringFixed(6) != "8.500000" || p.balance != -150 {
		t.Fatalf("debt must not generate revenue: %+v %+v", p, used)
	}
	recovered := p.credit(300, decimal.NewFromInt(6), false)
	if recovered.StringFixed(6) != "3.000000" || p.paid.StringFixed(6) != "3.000000" {
		t.Fatalf("debt recovery must be separate from wallet balance: %s %s", recovered, p.paid)
	}
}

func TestOperatingDateWindowsAreBeijingCalendarDays(t *testing.T) {
	now := time.Date(2026, 12, 9, 16, 10, 0, 0, time.UTC)
	w, err := NewWindow("today", "", "", now)
	if err != nil || w.start.UTC().Format(time.RFC3339) != "2026-12-09T16:00:00Z" || w.end.Sub(w.start) != 24*time.Hour {
		t.Fatalf("wrong window: %+v %v", w, err)
	}
	for _, args := range [][3]string{{"today", "2026-12-08", ""}, {"", "2026-12-11", "2026-12-10"}, {"oops", "", ""}, {"", "2026-12-08", "2026-12-11"}} {
		if _, err := NewWindow(args[0], args[1], args[2], now); err == nil {
			t.Fatalf("expected invalid period: %v", args)
		}
	}
}
