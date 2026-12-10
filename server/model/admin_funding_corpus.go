package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const AdminOfflineFundingFileEnv = "ZTAPI_ADMIN_OFFLINE_FUNDING_FILE"

const maxAdminOfflineFundingFileBytes = 128 << 10

type adminOfflineFundingAccount struct {
	UserID    int    `json:"user_id"`
	Username  string `json:"username"`
	NetMicroU int64  `json:"net_micro_u"`
	LedgerIDs []int  `json:"ledger_ids"`
}

type adminOfflineFundingCorpus struct {
	Accounts []adminOfflineFundingAccount
	Internal []adminInternalFundingAccount
}

type adminInternalFundingAccount struct {
	UserID   int    `json:"user_id"`
	Username string `json:"username"`
}

var adminOfflineFunding atomic.Pointer[adminOfflineFundingCorpus]

// InitAdminOfflineFunding loads optional private operating evidence at startup.
// A configured file is never partially loaded, and errors never include data
// or paths from the corpus.
func InitAdminOfflineFunding() error {
	adminOfflineFunding.Store(nil)
	path, configured := os.LookupEnv(AdminOfflineFundingFileEnv)
	if !configured {
		return nil
	}
	corpus, err := readAdminOfflineFundingFile(path)
	if err != nil {
		return fmt.Errorf("%s: %w", AdminOfflineFundingFileEnv, err)
	}
	adminOfflineFunding.Store(corpus)
	return nil
}

func adminOfflineFundingAccounts() []adminOfflineFundingAccount {
	if corpus := adminOfflineFunding.Load(); corpus != nil {
		return corpus.Accounts
	}
	return nil
}

func adminInternalFundingAccounts() []adminInternalFundingAccount {
	if corpus := adminOfflineFunding.Load(); corpus != nil {
		return corpus.Internal
	}
	return nil
}

func readAdminOfflineFundingFile(path string) (*adminOfflineFundingCorpus, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("must specify an absolute file path")
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		return nil, errors.New("must refer to a readable regular file, not a link")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open corpus file")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return nil, errors.New("corpus file changed while opening")
	}
	// Windows access is controlled by the provisioned directory/file ACLs.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("corpus file must not grant group or other access")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxAdminOfflineFundingFileBytes+1))
	if err != nil || len(data) > maxAdminOfflineFundingFileBytes {
		return nil, errors.New("corpus file unreadable or too large")
	}
	return parseAdminOfflineFundingCorpus(data)
}

func parseAdminOfflineFundingCorpus(data []byte) (*adminOfflineFundingCorpus, error) {
	const maxAccounts, maxLedgerIDsPerAccount = 64, 128
	if !utf8.Valid(data) || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(data)) != nil {
		return nil, errors.New("invalid corpus JSON")
	}
	var root map[string]json.RawMessage
	var version int
	var rows []json.RawMessage
	if common.Unmarshal(data, &root) != nil || (len(root) != 2 && (len(root) != 3 || root["reviewed_internal"] == nil)) ||
		common.Unmarshal(root["version"], &version) != nil || version != 1 ||
		common.Unmarshal(root["accounts"], &rows) != nil || rows == nil || len(rows) > maxAccounts {
		return nil, errors.New("invalid corpus version or account list")
	}
	corpus := &adminOfflineFundingCorpus{Accounts: make([]adminOfflineFundingAccount, 0, len(rows))}
	users, ledgerIDs, usernames := map[int]bool{}, map[int]bool{}, map[string]bool{}
	for index, raw := range rows {
		var fields map[string]json.RawMessage
		var row adminOfflineFundingAccount
		if common.Unmarshal(raw, &fields) != nil || len(fields) != 4 ||
			common.Unmarshal(fields["user_id"], &row.UserID) != nil ||
			common.Unmarshal(fields["username"], &row.Username) != nil ||
			common.Unmarshal(fields["net_micro_u"], &row.NetMicroU) != nil ||
			common.Unmarshal(fields["ledger_ids"], &row.LedgerIDs) != nil ||
			row.UserID <= 0 || users[row.UserID] || row.Username == "" || len(row.Username) > 255 || usernames[row.Username] ||
			strings.ContainsRune(row.Username, utf8.RuneError) || strings.IndexFunc(row.Username, unicode.IsSpace) >= 0 || strings.IndexFunc(row.Username, unicode.IsControl) >= 0 ||
			len(row.LedgerIDs) == 0 || len(row.LedgerIDs) > maxLedgerIDsPerAccount ||
			row.NetMicroU <= 0 || row.NetMicroU%2 != 0 || row.NetMicroU > int64(len(row.LedgerIDs))*maxBalanceLedgerQuota*2 {
			return nil, fmt.Errorf("invalid corpus account at index %d", index)
		}
		for _, id := range row.LedgerIDs {
			if id <= 0 || ledgerIDs[id] {
				return nil, fmt.Errorf("invalid or duplicate corpus ledger ID at account index %d", index)
			}
			ledgerIDs[id] = true
		}
		users[row.UserID], usernames[row.Username] = true, true
		corpus.Accounts = append(corpus.Accounts, row)
	}
	if raw := root["reviewed_internal"]; raw != nil {
		var internal []json.RawMessage
		if common.Unmarshal(raw, &internal) != nil || internal == nil || len(internal) > maxAccounts {
			return nil, errors.New("invalid reviewed internal list")
		}
		for i, item := range internal {
			var values map[string]json.RawMessage
			var row adminInternalFundingAccount
			if common.Unmarshal(item, &values) != nil || len(values) != 2 ||
				common.Unmarshal(values["user_id"], &row.UserID) != nil || common.Unmarshal(values["username"], &row.Username) != nil ||
				row.UserID <= 0 || row.UserID == 107 || users[row.UserID] || usernames[row.Username] ||
				row.Username == "" || len(row.Username) > 255 || strings.ContainsRune(row.Username, utf8.RuneError) ||
				strings.IndexFunc(row.Username, unicode.IsSpace) >= 0 || strings.IndexFunc(row.Username, unicode.IsControl) >= 0 {
				return nil, fmt.Errorf("invalid reviewed internal account at index %d", i)
			}
			users[row.UserID], usernames[row.Username] = true, true
			corpus.Internal = append(corpus.Internal, row)
		}
	}
	return corpus, nil
}
