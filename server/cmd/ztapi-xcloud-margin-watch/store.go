package main

import (
	"context"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"time"
)

func monitorOps(ctx context.Context, db *gorm.DB) pollOps {
	tx := db.WithContext(ctx)
	return pollOps{
		match: func(src string, ch int, cred, id string) (bool, error) {
			return model.XcloudSampleMatch(tx, src, ch, cred, id)
		},
		record: func(f debit) error {
			return model.RecordXcloudSampleDebit(tx, model.XcloudSampleDebit{
				BillID: f.bill, CredentialSHA256: f.credential, UpstreamRequestID: f.request, SourceModel: f.source, Group: f.group, CashMicroU: f.cash, EvidenceSHA256: f.evidence,
			})
		},
		observe: func(src string, ch int, cred string, at time.Time) error {
			return model.ObserveXcloudSamplePoll(tx, src, ch, cred, at)
		},
	}
}
