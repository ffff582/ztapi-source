package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func decodeBasis(manifest, proof io.Reader, key string) (cashBasis, error) {
	var b cashBasis
	bad := errors.New("invalid funding manifest or evidence")
	raw, err := io.ReadAll(io.LimitReader(manifest, 8193))
	if err != nil || len(raw) > 8192 || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil ||
		common.DecodeJsonStrict(bytes.NewReader(raw), &b) != nil || !b.valid(key) {
		return cashBasis{}, bad
	}
	h := sha256.New()
	const maxProof = 8 << 20
	n, err := io.Copy(h, io.LimitReader(proof, maxProof+1))
	if err != nil || n == 0 || n > maxProof || hex.EncodeToString(h.Sum(nil)) != b.RateEvidenceSHA256 {
		return cashBasis{}, bad
	}
	return b, nil
}

func run(ctx context.Context, args []string) (report, error) {
	var empty report
	key := os.Getenv("XCLOUD_MARGIN_TOKEN")
	m, e := os.Open(os.Getenv("XCLOUD_MARGIN_BASIS_FILE"))
	if e != nil {
		return empty, errors.New("funding manifest unavailable")
	}
	defer m.Close()
	p, e := os.Open(os.Getenv("XCLOUD_MARGIN_RATE_EVIDENCE_FILE"))
	if e != nil {
		return empty, errors.New("funding evidence unavailable")
	}
	defer p.Close()
	b, e := decodeBasis(m, p, key)
	if e != nil {
		return empty, e
	}

	client := readClient(nil)
	defer client.CloseIdleConnections()
	if args[0] == "collect-visible" {
		dsn := os.Getenv("XCLOUD_MARGIN_DB_DSN")
		if dsn == "" {
			return empty, errors.New("monitor database is not configured")
		}
		var dialect gorm.Dialector
		switch os.Getenv("XCLOUD_MARGIN_DB_DRIVER") {
		case "mysql":
			dialect = mysql.Open(dsn)
		case "postgres":
			dialect = postgres.Open(dsn)
		default:
			return empty, errors.New("expected mysql or postgres monitor database")
		}
		// No defaults, migrations, service globals or production DDL from this entry point.
		db, e := gorm.Open(dialect, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		if e != nil {
			return empty, errors.New("monitor database unavailable")
		}
		conn, e := db.DB()
		if e != nil {
			return empty, errors.New("monitor database unavailable")
		}
		defer conn.Close()
		conn.SetMaxOpenConns(1)

		return pollVisible(ctx, client, key, b, os.Getenv("XCLOUD_MARGIN_STATE_DIR"), time.Now().UTC(), monitorOps(ctx, db))
	}
	var base checkpoint
	if args[0] == "check-delta" {
		base, e = loadBaseline(args[1], key)
		if e != nil {
			return empty, e
		}
	}
	cur, facts, e := observe(ctx, client, key, b)
	if e != nil {
		return empty, e
	}
	if args[0] == "capture-prelaunch" {
		if e = saveBaseline(args[1], cur, key); e != nil {
			return empty, e
		}
		return empty, errBaselineSaved
	}
	if _, e = delta(base, cur, facts); e != nil {
		return empty, e
	}
	return empty, errDeltaOnly
}

var errBaselineSaved = errors.New("diagnostic baseline saved; no health heartbeat")
var errDeltaOnly = errors.New("wallet deltas agree with visible rows; diagnostic only")

func command(args []string, out io.Writer) int {
	watch := len(args) == 2 && args[0] == "collect-visible" && args[1] == "--watch"
	if !(watch || len(args) == 1 && args[0] == "collect-visible" || len(args) == 2 && (args[0] == "capture-prelaunch" || args[0] == "check-delta") && args[1] != "") {
		fmt.Fprintln(out, "usage: ztapi-xcloud-margin-watch collect-visible [--watch] | capture-prelaunch NEW_FILE | check-delta BASELINE_FILE")
		return 2
	}
	root, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	lastHealthyAt := time.Now()
	hadFailure := false
	for {
		ctx, cancel := context.WithTimeout(root, 90*time.Second)
		r, e := run(ctx, args)
		cancel()
		now := time.Now()
		fmt.Fprintf(out, "matched_or_replayed=%d unresolved=%d credential_heartbeats=%d withheld_models=%v\n", r.Recorded, r.Unresolved, r.Healthy, r.Blocked)
		code := 0
		if e != nil {
			fmt.Fprintln(out, e)
			hadFailure = true
			stale := now.Sub(lastHealthyAt)
			if watch && stale >= 7*time.Minute {
				fmt.Fprintf(out, "warning: route_heartbeat_nearing_expiry=true stale_sec=%d\n", int(stale.Seconds()))
			}
			code = 1
			if errors.Is(e, errBaselineSaved) || errors.Is(e, errDeltaOnly) {
				code = 3
			}
		} else if r.Healthy > 0 {
			if hadFailure {
				fmt.Fprintf(out, "route_heartbeat_recovered=true stale_sec=%d\n", int(now.Sub(lastHealthyAt).Seconds()))
				hadFailure = false
			}
			lastHealthyAt = now
		}
		if !watch || errors.Is(e, errQuarantineStorage) {
			return code
		}
		wait := watchDelay(os.Getenv("XCLOUD_MARGIN_TOKEN"), e)
		select {
		case <-root.Done():
			return 0
		case <-time.After(wait):
		}
	}
}

func watchDelay(token string, err error) time.Duration {
	h := sha256.Sum256([]byte(token))
	var rl supplierRateLimitError
	if errors.As(err, &rl) && rl.retryAfter > 0 {
		jitter := time.Duration(int(h[1])%16) * time.Second
		base := rl.retryAfter
		if base < 120*time.Second {
			base = 120 * time.Second
		}
		return base + jitter
	}
	if err != nil && strings.Contains(err.Error(), "HTTP 429") {
		// Xcloud rate-limits /api/log/token per outbound IP across sibling groups.
		// Back off well past the 60s window with wide jitter while staying inside the 10m route TTL.
		return 120*time.Second + time.Duration(int(h[1])%31)*time.Second
	}
	jitter := time.Duration(int(h[0])%21) * time.Second
	return 95*time.Second + jitter
}

func main() { os.Exit(command(os.Args[1:], os.Stderr)) }
