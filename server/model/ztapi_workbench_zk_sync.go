package model

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ZTAPIWorkbenchZkGenesisHash       = "0000000000000000000000000000000000000000000000000000000000000000"
	ZTAPIWorkbenchZkMaxCiphertextB64  = 2 * 1024 * 1024
	ZTAPIWorkbenchZkMinEligibleQuota  = int64(500_000) // >= 1.0 U 累计消耗或当前余额门槛，防零余额批量白嫖对象槽位
)

var (
	ErrZTAPIWorkbenchZkInvalidInput  = errors.New("zk_sync_invalid_input")
	ErrZTAPIWorkbenchZkConflict      = errors.New("zk_sync_conflict")
	ErrZTAPIWorkbenchZkAuthRejected  = errors.New("zk_sync_auth_rejected")
	ErrZTAPIWorkbenchZkQuotaRequired = errors.New("zk_sync_quota_required")
	ErrZTAPIWorkbenchZkPayloadLimit  = errors.New("zk_sync_quota_exceeded")
)

// ZTAPIWorkbenchZkSyncSlot 仅持久化客户端端到端加密后的零知识密文信封与乐观锁哈希链；
// 服务端永不接触恢复助记词、主同步密钥或明文数据，且对 slotAuthToken 仅存储单向 SHA-256 摘要。
type ZTAPIWorkbenchZkSyncSlot struct {
	UserID           int       `gorm:"primaryKey"`
	KeyID            string    `gorm:"type:varchar(64);not null"`
	KDF              string    `gorm:"type:varchar(24);not null"`
	SlotAuthSHA256   string    `gorm:"type:varchar(64);not null"`
	SaltBase64       string    `gorm:"type:varchar(128);not null"`
	Revision         int64     `gorm:"type:bigint;not null"`
	PrevHash         string    `gorm:"type:varchar(64);not null"`
	NonceBase64      string    `gorm:"type:varchar(64);not null"`
	CiphertextBase64 string    `gorm:"type:longtext;not null"`
	TagBase64        string    `gorm:"type:varchar(64);not null"`
	EnvelopeHash     string    `gorm:"type:varchar(64);not null"`
	CreatedAt        time.Time `gorm:"not null"`
	UpdatedAt        time.Time `gorm:"not null"`
}

func (ZTAPIWorkbenchZkSyncSlot) TableName() string {
	return "ztapi_workbench_zk_sync_slots"
}

type ZTAPIWorkbenchZkEnvelopeInput struct {
	AccountID        int    `json:"accountId"`
	KeyID            string `json:"keyId"`
	KDF              string `json:"kdf"`
	SlotAuthToken    string `json:"slotAuthToken"`
	SaltBase64       string `json:"saltBase64"`
	BaseRevision     int64  `json:"baseRevision"`
	PrevHash         string `json:"prevHash"`
	Revision         int64  `json:"revision"`
	NonceBase64      string `json:"nonceBase64"`
	CiphertextBase64 string `json:"ciphertextBase64"`
	TagBase64        string `json:"tagBase64"`
	EnvelopeHash     string `json:"envelopeHash"`
}

type ZTAPIWorkbenchZkPublicEnvelope struct {
	AccountID        int    `json:"accountId"`
	KeyID            string `json:"keyId"`
	KDF              string `json:"kdf"`
	SaltBase64       string `json:"saltBase64"`
	Revision         int64  `json:"revision"`
	PrevHash         string `json:"prevHash"`
	NonceBase64      string `json:"nonceBase64"`
	CiphertextBase64 string `json:"ciphertextBase64"`
	TagBase64        string `json:"tagBase64"`
	EnvelopeHash     string `json:"envelopeHash"`
}

func hashZkSlotAuthToken(token string) (string, bool) {
	trimmed := strings.TrimSpace(token)
	if len(trimmed) < 32 || len(trimmed) > 256 {
		return "", false
	}
	if _, err := hex.DecodeString(trimmed); err != nil {
		return "", false
	}
	sum := sha256.Sum256([]byte(strings.ToLower(trimmed)))
	return hex.EncodeToString(sum[:]), true
}

func validHex64(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func ensureZkSyncSlotTable(db *gorm.DB) error {
	if db == nil {
		return errors.New("database unavailable")
	}
	if !db.Migrator().HasTable(&ZTAPIWorkbenchZkSyncSlot{}) {
		return db.AutoMigrate(&ZTAPIWorkbenchZkSyncSlot{})
	}
	return nil
}

func PutZTAPIWorkbenchZkSyncSlot(userID int, in ZTAPIWorkbenchZkEnvelopeInput) (int64, error) {
	if userID <= 0 || in.AccountID != userID {
		return 0, ErrZTAPIWorkbenchZkInvalidInput
	}
	if len(in.KeyID) < 16 || len(in.KeyID) > 64 {
		return 0, ErrZTAPIWorkbenchZkInvalidInput
	}
	kdf := in.KDF
	if kdf == "" {
		kdf = "argon2id"
	}
	if kdf != "argon2id" && kdf != "scrypt" {
		return 0, ErrZTAPIWorkbenchZkInvalidInput
	}
	authHash, ok := hashZkSlotAuthToken(in.SlotAuthToken)
	if !ok {
		return 0, ErrZTAPIWorkbenchZkInvalidInput
	}
	if len(in.SaltBase64) < 16 || len(in.SaltBase64) > 128 ||
		len(in.NonceBase64) < 24 || len(in.NonceBase64) > 64 ||
		len(in.TagBase64) < 16 || len(in.TagBase64) > 64 ||
		len(in.CiphertextBase64) == 0 {
		return 0, ErrZTAPIWorkbenchZkInvalidInput
	}
	if len(in.CiphertextBase64) > ZTAPIWorkbenchZkMaxCiphertextB64 {
		return 0, ErrZTAPIWorkbenchZkPayloadLimit
	}
	if in.BaseRevision < 0 || in.Revision != in.BaseRevision+1 ||
		!validHex64(in.PrevHash) || !validHex64(in.EnvelopeHash) {
		return 0, ErrZTAPIWorkbenchZkInvalidInput
	}
	if err := ensureZkSyncSlotTable(DB); err != nil {
		return 0, err
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		var u User
		if err := tx.Select("id", "status", "quota", "used_quota").Where("id = ?", userID).First(&u).Error; err != nil {
			return err
		}
		if int64(u.Quota)+int64(u.UsedQuota) < ZTAPIWorkbenchZkMinEligibleQuota {
			return ErrZTAPIWorkbenchZkQuotaRequired
		}

		var current ZTAPIWorkbenchZkSyncSlot
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ?", userID).
			First(&current).Error
		now := time.Now().UTC()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if in.BaseRevision != 0 || in.PrevHash != ZTAPIWorkbenchZkGenesisHash {
				return ErrZTAPIWorkbenchZkConflict
			}
			row := ZTAPIWorkbenchZkSyncSlot{
				UserID:           userID,
				KeyID:            in.KeyID,
				KDF:              kdf,
				SlotAuthSHA256:   authHash,
				SaltBase64:       in.SaltBase64,
				Revision:         in.Revision,
				PrevHash:         in.PrevHash,
				NonceBase64:      in.NonceBase64,
				CiphertextBase64: in.CiphertextBase64,
				TagBase64:        in.TagBase64,
				EnvelopeHash:     in.EnvelopeHash,
				CreatedAt:        now,
				UpdatedAt:        now,
			}
			if createErr := tx.Create(&row).Error; createErr != nil {
				msg := strings.ToLower(createErr.Error())
				if errors.Is(createErr, gorm.ErrDuplicatedKey) ||
					strings.Contains(msg, "duplicate entry") ||
					strings.Contains(msg, "unique constraint") ||
					strings.Contains(msg, "error 1062") {
					return ErrZTAPIWorkbenchZkConflict
				}
				return createErr
			}
			return nil
		}
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(current.SlotAuthSHA256), []byte(authHash)) != 1 {
			return ErrZTAPIWorkbenchZkAuthRejected
		}
		if in.BaseRevision != current.Revision || in.PrevHash != current.EnvelopeHash {
			return ErrZTAPIWorkbenchZkConflict
		}
		res := tx.Model(&ZTAPIWorkbenchZkSyncSlot{}).
			Where("user_id = ? AND revision = ? AND envelope_hash = ?", userID, current.Revision, current.EnvelopeHash).
			Updates(map[string]any{
				"key_id":            in.KeyID,
				"kdf":               kdf,
				"salt_base64":       in.SaltBase64,
				"revision":          in.Revision,
				"prev_hash":         in.PrevHash,
				"nonce_base64":      in.NonceBase64,
				"ciphertext_base64": in.CiphertextBase64,
				"tag_base64":        in.TagBase64,
				"envelope_hash":     in.EnvelopeHash,
				"updated_at":        now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrZTAPIWorkbenchZkConflict
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return in.Revision, nil
}

func GetZTAPIWorkbenchZkSyncSlot(userID int, optionalSlotAuthToken string) (*ZTAPIWorkbenchZkPublicEnvelope, error) {
	if userID <= 0 {
		return nil, ErrZTAPIWorkbenchZkInvalidInput
	}
	if err := ensureZkSyncSlotTable(DB); err != nil {
		return nil, err
	}
	var current ZTAPIWorkbenchZkSyncSlot
	err := DB.Where("user_id = ?", userID).First(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(optionalSlotAuthToken) != "" {
		authHash, ok := hashZkSlotAuthToken(optionalSlotAuthToken)
		if !ok || subtle.ConstantTimeCompare([]byte(current.SlotAuthSHA256), []byte(authHash)) != 1 {
			return nil, ErrZTAPIWorkbenchZkAuthRejected
		}
	}
	return &ZTAPIWorkbenchZkPublicEnvelope{
		AccountID:        current.UserID,
		KeyID:            current.KeyID,
		KDF:              current.KDF,
		SaltBase64:       current.SaltBase64,
		Revision:         current.Revision,
		PrevHash:         current.PrevHash,
		NonceBase64:      current.NonceBase64,
		CiphertextBase64: current.CiphertextBase64,
		TagBase64:        current.TagBase64,
		EnvelopeHash:     current.EnvelopeHash,
	}, nil
}
