package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const maxAttestation = 1 << 20

func realDirectory(dir string) bool {
	resolved, err := filepath.EvalSymlinks(dir)
	return err == nil && resolved == dir
}

func validateCandidatePath(path string) error {
	dir := filepath.Dir(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Base(path) != "attestation.json" || filepath.Base(dir) != "cost" ||
		!strings.HasPrefix(filepath.Base(filepath.Dir(dir)), "yunxin-image3-multiref-") {
		return errors.New("multiref_requires_independent_release_attestation")
	}
	if !realDirectory(dir) {
		return errors.New("multiref_attestation_directory_not_real")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return errors.New("multiref_attestation_directory_not_private")
	}
	return nil
}

func openPrivateFile(path string) (*os.File, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		return nil, nil, errors.New("multiref_private_file_identity_failed")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || !isSingleLink(f, actual) ||
		(runtime.GOOS != "windows" && actual.Mode().Perm() != 0o600) {
		f.Close()
		return nil, nil, errors.New("multiref_private_file_identity_failed")
	}
	return f, actual, nil
}

func readPrivateFile(path string, limit int) ([]byte, os.FileInfo, error) {
	f, info, err := openPrivateFile(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	if info.Size() <= 0 || info.Size() > int64(limit) {
		return nil, nil, errors.New("multiref_private_file_size_failed")
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || int64(len(raw)) != info.Size() {
		return nil, nil, errors.New("multiref_private_file_read_failed")
	}
	return raw, info, nil
}

func readSealedAttestation(path string) (model.ZTAPIReferralCostAttestation, []byte, os.FileInfo, error) {
	var att model.ZTAPIReferralCostAttestation
	raw, info, err := readPrivateFile(path, maxAttestation)
	if err != nil || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil || common.Unmarshal(raw, &att) != nil ||
		att.Version != 1 || !validSHA(att.CatalogSHA256, 64) || att.TransitionCatalogSHA256 != "" ||
		att.TransitionPriceGate != nil || att.TransitionExpiresAt != 0 {
		return att, nil, nil, errors.New("multiref_sealed_baseline_attestation_required")
	}
	return att, raw, info, nil
}

func encodeAttestation(att model.ZTAPIReferralCostAttestation) ([]byte, error) {
	raw, err := common.Marshal(att)
	if err != nil || len(raw) >= maxAttestation {
		return nil, errors.New("multiref_attestation_encoding_failed")
	}
	return append(raw, '\n'), nil
}

func atomicReplace(path string, expected os.FileInfo, payload []byte) error {
	return atomicReplaceChecked(path, expected, nil, payload)
}

func atomicReplaceChecked(path string, expected os.FileInfo, expectedRaw, payload []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".multiref-attestation-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := copyFileOwner(f, expected); err != nil {
		return err
	}
	if _, err := f.Write(payload); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	old, current, err := openPrivateFile(path)
	if err != nil {
		return err
	}
	if !os.SameFile(expected, current) {
		old.Close()
		return errors.New("multiref_attestation_target_changed")
	}
	if expectedRaw != nil {
		raw, readErr := io.ReadAll(io.LimitReader(old, maxAttestation+1))
		if readErr != nil || !bytes.Equal(raw, expectedRaw) {
			old.Close()
			return errors.New("multiref_attestation_target_changed")
		}
	}
	if err := old.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDirectory(dir)
}
