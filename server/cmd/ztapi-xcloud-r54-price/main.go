// Offline candidate pricing only: no credentials, database, suppliers or apply mode.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

func run(mode string, in io.Reader, out io.Writer) error {
	if mode != "quote" && mode != "check" {
		return errors.New("expected quote or check")
	}
	const limit = 8192
	body, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(body) > limit {
		return errors.New("unreadable or oversized candidate input")
	}
	var req struct {
		Model    string            `json:"model"`
		Group    string            `json:"group"`
		Channel  int               `json:"channel"`
		Usage    map[string]*int64 `json:"usage"`
		Actual   *int64            `json:"actual_cash_micro_u"`
		Proposed *int64            `json:"proposed_quota"`
	}
	if common.RejectDuplicateJsonObjectMembers(bytes.NewReader(body)) != nil || common.DecodeJsonStrict(bytes.NewReader(body), &req) != nil {
		return errors.New("invalid candidate input")
	}
	units := make(map[string]int64, len(req.Usage))
	for dim, n := range req.Usage {
		if n == nil {
			return errors.New("unknown usage is not zero")
		}
		units[dim] = *n
	}
	rule, err := model.BuildZTAPIXcloudR54CandidatePrice(req.Model, req.Channel, req.Group, nil)
	if err != nil {
		return err
	}
	if mode == "check" {
		if req.Actual == nil || req.Proposed == nil {
			return errors.New("receipt cash and proposed quota required for check")
		}
		if err := rule.CheckReceipt(units, *req.Proposed, *req.Actual); err != nil {
			return err
		}
	} else if req.Actual != nil || req.Proposed != nil {
		return errors.New("quote cannot depend on an actual bill or proposed charge")
	}
	q, err := rule.Quote(units)
	if err != nil {
		return err
	}
	result := struct {
		model.ZTAPIXcloudR54CandidateQuote
		CheckedCash *int64 `json:"checked_input_cash_micro_u,omitempty"`
	}{q, req.Actual}
	b, err := common.Marshal(result)
	if err != nil {
		return err
	}
	_, err = out.Write(append(b, '\n'))
	return err
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: ztapi-xcloud-r54-price quote|check < input.json")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
