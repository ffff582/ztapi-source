package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const testKey = "sk-test-only-value"
const charge = `{"id":7,"type":2,"request_id":"wire-1","model_name":"gpt-6.1-terra","group":"gpt-plus","created_at":20,"quota":41,"prompt_tokens":999999}`

func basis() cashBasis {
	return cashBasis{Group: "gpt-plus", KeySHA256: sum(testKey), QuotaPerCredit: 500000, CashPerCredit: "0.5", From: 10, Until: 30, RateEvidenceSHA256: sum("synthetic account funding receipt")}
}

func envelope(row string) string { return `{"success":true,"data":[` + row + `]}` }

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func collectFixture(t *testing.T, b cashBasis, body string, reject bool) ([]debit, error) {
	t.Helper()
	n := 0
	client := readClient(transport(func(r *http.Request) (*http.Response, error) {
		n++
		if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.Host != "www.xcloudtoken.com" || r.URL.RawQuery != "" || r.Body != nil {
			t.Fatal("non-read or unpinned endpoint")
		}
		switch r.URL.Path {
		case "/api/status":
			if r.Header.Get("Authorization") != "" {
				t.Fatal("unneeded credential on status")
			}
			return response(200, `{"data":{"quota_per_unit":500000}}`), nil
		case "/api/log/token":
			if r.Header.Get("Authorization") != "Bearer "+testKey {
				t.Fatal("missing token authentication")
			}
			return response(200, body), nil
		default:
			t.Fatal("undocumented endpoint")
			return nil, nil
		}
	}))
	var out []debit
	_, err := collect(context.Background(), client, testKey, b, func(d debit) error {
		if reject {
			return errors.New("synthetic private upstream detail")
		}
		out = append(out, d)
		return nil
	})
	if !b.valid(testKey) && n != 0 {
		t.Fatal("used credentials before validating cash basis")
	}
	return out, err
}

func TestMatchedReceiptsButNeverCoverage(t *testing.T) {
	for _, shape := range []string{envelope(charge), `{"success":true,"data":{"items":[` + charge + `],"total":1,"page":1}}`} {
		f, err := collectFixture(t, basis(), shape, false)
		if !errors.Is(err, errCoverage) || len(f) != 1 || f[0].cash != 41 || f[0].request != "wire-1" || f[0].channel != 7 || f[0].credential != sum(testKey) || len(f[0].evidence) != 64 || f[0].bill == "" {
			t.Fatal("matched debit or incomplete-coverage invariant failed")
		}
		again, _ := collectFixture(t, basis(), envelope(strings.Replace(charge, `"id":7`, `"id":11`, 1)), false)
		if len(again) != 1 || again[0] != f[0] {
			t.Fatal("display row number changed replay identity")
		}
	}
	for _, empty := range []string{envelope(""), `{"success":true,"data":{"items":[],"has_more":false}}`} {
		f, err := collectFixture(t, basis(), empty, false)
		if len(f) != 0 || !errors.Is(err, errCoverage) {
			t.Fatal("empty list claimed coverage")
		}
	}
}

func TestLargeVisibleStatementKeepsTailAndRejectsOversize(t *testing.T) {
	filler := `{"type":5,"model_name":"unrelated","quota":0}`
	for _, n := range []int{672, 2048, 2049} {
		rows := strings.Repeat(filler+",", n-1) + charge
		got, err := collectFixture(t, basis(), envelope(rows), false)
		if n > 2048 {
			if err == nil || len(got) != 0 || errors.Is(err, errCoverage) {
				t.Fatal("oversize statement must fail as a whole")
			}
		} else if !errors.Is(err, errCoverage) || len(got) != 1 || got[0].request != "wire-1" {
			t.Fatalf("failed to read the last of %d visible rows: %v", n, err)
		}
	}
	rows := charge + "," + strings.Repeat(filler+",", 670) + charge
	got, err := collectFixture(t, basis(), envelope(rows), false)
	if len(got) != 0 || !errors.Is(err, errUnresolved) {
		t.Fatal("duplicate beyond the old row bound was not rejected")
	}
}

func TestRejectUnknownAndAmbiguousMoney(t *testing.T) {
	for name, row := range map[string]string{
		"missing id":                        strings.Replace(charge, `"request_id":"wire-1",`, "", 1),
		"nested upstream id not gateway id": strings.Replace(charge, "request_id", "upstream_request_id", 1),
		"wrong group":                       strings.Replace(charge, "gpt-plus", "claude-max", 1),
		"no cash":                           strings.Replace(charge, `"quota":41,`, "", 1),
		"fraction":                          strings.Replace(charge, "41", "4.1", 1),
		"negative":                          strings.Replace(charge, "41", "-1", 1),
		"overflow":                          strings.Replace(charge, "41", "9223372036854775808", 1),
		"cash basis expired":                strings.Replace(charge, "20,", "30,", 1),
		"duplicate":                         charge + "," + charge,
		"duplicate amount":                  strings.Replace(charge, `"quota":41`, `"quota":11,"quota":41`, 1),
		"case variant field":                strings.Replace(charge, `"quota":41`, `"Quota":41`, 1),
		"refund":                            strings.Replace(charge, `"type":2`, `"type":6`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			f, err := collectFixture(t, basis(), envelope(row), false)
			if len(f) != 0 || err == nil || errors.Is(err, errCoverage) {
				t.Fatal("ambiguous money accepted as processed")
			}
		})
	}
	b := basis()
	b.KeySHA256 = sum("other account")
	if f, e := collectFixture(t, b, envelope(charge), false); len(f) != 0 || e == nil {
		t.Fatal("wrong key accepted")
	}
	b = basis()
	b.CashPerCredit = "1"
	if f, e := collectFixture(t, b, envelope(charge), false); len(f) != 0 || e == nil {
		t.Fatal("unsupported conversion")
	}
	if f, e := collectFixture(t, basis(), envelope(charge), true); len(f) != 0 || e == nil || errors.Is(e, errCoverage) || strings.Contains(e.Error(), "private") {
		t.Fatal("unmatched debit treated as handled or leaked details")
	}
}

func TestReadFailuresStayPrivate(t *testing.T) {
	for _, mode := range []string{"redirect", "429", "unauthorized", "unit drift", "oversize", "supplier error", "missing data"} {
		t.Run(mode, func(t *testing.T) {
			client := readClient(transport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "www.xcloudtoken.com" {
					t.Fatal("followed redirect")
				}
				if r.URL.Path == "/api/status" && mode != "unit drift" {
					return response(200, `{"data":{"quota_per_unit":500000}}`), nil
				}
				switch mode {
				case "redirect":
					res := response(302, "private")
					res.Header.Set("Location", "https://untrusted.invalid")
					return res, nil
				case "429":
					return response(429, "private"), nil
				case "unauthorized":
					return response(401, "private"), nil
				case "unit drift":
					return response(200, `{"data":{"quota_per_unit":1000}}`), nil
				case "oversize":
					return response(200, strings.Repeat("p", maxBody+1)), nil
				case "supplier error":
					return response(200, `{"success":false,"message":"private"}`), nil
				default:
					return response(200, `{"success":true,"data":null}`), nil
				}
			}))
			_, err := collect(context.Background(), client, testKey, basis(), func(debit) error { t.Fatal("unexpected write"); return nil })
			if err == nil || errors.Is(err, errCoverage) || strings.Contains(err.Error(), "private") {
				t.Fatal("unsafe read failure")
			}
		})
	}
	if c := readClient(nil); c.Timeout <= 0 || c.Timeout > time.Minute {
		t.Fatal("unbounded supplier read")
	}
}
