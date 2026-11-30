package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
)

type wallet struct{ Used, Available, Expires int64 }
type checkpoint struct {
	Binding    string
	ObservedAt int64
	Wallet     wallet
	Rows       map[string]string // account-scoped bill digest -> normalized receipt digest
}

func walletRead(ctx context.Context, c *http.Client, key string, b cashBasis) (wallet, error) {
	obj, e := read(ctx, c, "/api/usage/token/", key)
	if e != nil {
		return wallet{}, e
	}
	d, _ := field[object](obj, "data")
	used, u := field[int64](d, "total_used")
	available, a := field[int64](d, "total_available")
	expires, _ := field[int64](d, "expires_at")
	unlimited, limitedKnown := field[bool](d, "unlimited_quota")
	enabled, _ := field[bool](d, "model_limits_enabled")
	limits, _ := field[map[string]bool](d, "model_limits")
	if ok, _ := field[bool](obj, "success"); (obj["success"] != nil && !ok) || !u || !a || used < 0 || available < 0 || !limitedKnown || unlimited || !enabled || len(limits) != 3 || expires <= time.Now().Unix()+180 {
		return wallet{}, errors.New("restricted token wallet unconfirmed")
	}
	for name, group := range groups {
		if group == b.Group && !limits[name] {
			return wallet{}, errors.New("token model scope changed")
		}
	}
	return wallet{used, available, expires}, nil
}

func observe(ctx context.Context, c *http.Client, key string, b cashBasis) (checkpoint, map[string]debit, error) {
	var v checkpoint
	if !b.valid(key) {
		return v, nil, errors.New("invalid account binding")
	}
	before, e := walletRead(ctx, c, key, b)
	if e != nil {
		return v, nil, e
	}
	facts := map[string]debit{}
	_, e = scan(ctx, c, key, b, true, func(f debit) error { facts[f.bill] = f; return nil })
	if !errors.Is(e, errCoverage) {
		return v, nil, e
	}
	after, e := walletRead(ctx, c, key, b)
	if e != nil {
		return v, nil, e
	}
	if after != before {
		return v, nil, errors.New("wallet changed during statement read")
	}
	raw, _ := common.Marshal(b)
	v = checkpoint{Binding: sum(string(raw)), ObservedAt: time.Now().Unix(), Wallet: after, Rows: map[string]string{}}
	for id, f := range facts {
		v.Rows[id] = f.evidence
	}
	return v, facts, nil
}

func delta(base, v checkpoint, facts map[string]debit) (map[string]debit, error) {
	bad := errors.New("wallet delta or visible statement continuity not proven")
	if base.Binding != v.Binding || v.ObservedAt < base.ObservedAt || v.Wallet.Expires != base.Wallet.Expires ||
		base.Wallet.Used < 0 || v.Wallet.Used < base.Wallet.Used || v.Wallet.Available < 0 || base.Wallet.Available < v.Wallet.Available {
		return nil, bad
	}
	for id, hash := range base.Rows {
		if now, ok := v.Rows[id]; !ok || hash != now {
			return nil, bad
		}
	}
	newRows := map[string]debit{}
	var raw int64
	for id := range v.Rows {
		if _, old := base.Rows[id]; old {
			continue
		}
		f, ok := facts[id]
		if !ok || f.cash <= 0 || f.cash > math.MaxInt64-raw {
			return nil, bad
		}
		newRows[id] = f
		raw += f.cash
	}
	if raw != v.Wallet.Used-base.Wallet.Used || raw != base.Wallet.Available-v.Wallet.Available {
		return nil, bad
	}
	return newRows, nil
}

// The snapshot is an operator-owned diagnostic, never a route heartbeat.
// Authenticate it before interpreting history; never persist raw wire IDs.
type signedBaseline struct {
	Payload json.RawMessage
	MAC     string
}

func baselineMAC(raw []byte, key string) []byte {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte("ztapi/xcloud/prelaunch/v1\x00"))
	h.Write(raw)
	return h.Sum(nil)
}

const maxCheckpoint = 4 << 20

func saveBaseline(path string, v checkpoint, key string) error {
	raw, e := common.Marshal(v)
	if e != nil {
		return errResponse
	}
	wire, e := common.Marshal(signedBaseline{raw, hex.EncodeToString(baselineMAC(raw, key))})
	bad := errors.New("could not exclusively create and sync baseline")
	if e != nil || len(wire) > maxCheckpoint {
		return bad
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return bad
	}
	_, e = f.Write(wire)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil || ce != nil {
		return bad
	}
	return nil
}
func loadBaseline(path, key string) (checkpoint, error) {
	var v checkpoint
	bad := errors.New("baseline absent, incomplete, or not authenticated by this credential")
	f, e := os.Open(path)
	if e != nil {
		return v, bad
	}
	defer f.Close()
	buf, e := io.ReadAll(io.LimitReader(f, maxCheckpoint+1))
	var s signedBaseline
	if e != nil || len(buf) > maxCheckpoint || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(buf)) != nil || common.DecodeJsonStrict(bytes.NewReader(buf), &s) != nil {
		return v, bad
	}
	mac, e := hex.DecodeString(s.MAC)
	if e != nil || !hmac.Equal(mac, baselineMAC(s.Payload, key)) || common.DecodeJsonStrict(bytes.NewReader(s.Payload), &v) != nil || v.Rows == nil {
		return checkpoint{}, bad
	}
	return v, nil
}
