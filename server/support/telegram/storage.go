// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import "time"

type cursor struct {
	ID             int `gorm:"primaryKey;autoIncrement:false"`
	BotID, OwnerID int64
	Offset         int64
}

func (cursor) TableName() string { return "telegram_support_cursor" }

type group struct {
	ChatID       int64 `gorm:"primaryKey;autoIncrement:false"`
	Enabled      bool  `gorm:"not null"`
	LastCasualAt *time.Time
	UpdatedAt    time.Time
}

func (group) TableName() string { return "telegram_support_groups" }

type inbox struct {
	UpdateID                              int64 `gorm:"primaryKey;autoIncrement:false"`
	ChatID, SenderID                      int64
	MessageID, ThreadID                   int
	Date                                  int64
	Text                                  string `gorm:"type:text"`
	Command                               string
	Directed, Sensitive, Invalid, IsGroup bool
	OtherTarget, ContextFollowup          bool
	ContextPrepared                       bool `gorm:"not null;default:false"`
	BatchUpdateID                         int64
	Credential                            bool
	Username, DisplayName                 string
	// BindToken contains AES-GCM ciphertext, never the plaintext challenge.
	BindToken          string
	BindingAttempt     bool
	FileID, MIMEType   string
	FileSize           int64
	State              string `gorm:"size:24;index"`
	CallID             string `gorm:"size:64"`
	GrayPublicEvidence string
	CreatedAt          time.Time
}

func (inbox) TableName() string { return "telegram_support_inbox" }

type outbox struct {
	Key                     string `gorm:"primaryKey;size:128"`
	UpdateID                int64  `gorm:"index"`
	ChatID                  int64
	MessageID, ThreadID     int
	Text                    string `gorm:"type:text"`
	Kind                    string `gorm:"size:24"`
	State                   string `gorm:"size:16;index"`
	Attempts, SentMessageID int
	NextAttemptAt           time.Time `gorm:"index"`
	CreatedAt               time.Time
	BridgeEventID           string `gorm:"size:64;index"`
	BindingGeneration       string `gorm:"size:64"`
	ActorID                 int64
	Acknowledged            bool
	// Only gray_ready rows use origin routing. Legacy runners only consume pending.
	OriginChatID                    int64
	OriginMessageID, OriginThreadID int
	PrivateDetail                   string
}

func (outbox) TableName() string { return "telegram_support_outbox" }

type dialogue struct {
	Key                        string `gorm:"primaryKey;size:128"`
	ChatID, SenderID           int64
	ThreadID                   int
	ConversationID, PreviousID string `gorm:"size:64"`
	Generation                 int64
}

func (dialogue) TableName() string { return "telegram_support_dialogues" }

type preference struct {
	Key               string `gorm:"primaryKey;size:128"`
	Client, OS, Model string `gorm:"size:80"`
}

func (preference) TableName() string { return "telegram_support_preferences" }

type intake struct {
	ID                   string `gorm:"primaryKey;size:96"`
	SenderID, ChatID     int64
	ThreadID, MessageID  int
	Content              string `gorm:"type:text"`
	Status               string `gorm:"size:16"`
	EventKey, DedupKey   string `gorm:"index"`
	CreatedAt, UpdatedAt time.Time
}

func (intake) TableName() string { return "telegram_support_intakes" }
