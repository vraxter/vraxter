package cli

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// runVerifyRelease performs 100% offline air-gap verification of a Vraxter
// release using Ed25519 over SHA256SUMS.txt plus SHA-256 verification of the
// release artifacts on disk.
func runVerifyRelease(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vraxter verify-release", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		sumsPath     string
		sigPath      string
		pubSpec      string
		artifactsDir string
		allowPartial bool
	)
	fs.StringVar(&sumsPath, "sums", "SHA256SUMS.txt", "path to SHA256SUMS.txt")
	fs.StringVar(&sigPath, "sig", "", "path to Ed25519 signature file (defaults to <sums>.sig)")
	fs.StringVar(&pubSpec, "pub", OfficialReleasePubKeyHex, "Ed25519 release public key (64-char hex or file)")
	fs.StringVar(&artifactsDir, "dir", "", "directory containing release files (defaults to directory of --sums)")
	fs.BoolVar(&allowPartial, "allow-partial", false, "verify only artifacts present on disk instead of requiring every listed file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(sigPath) == "" {
		sigPath = sumsPath + ".sig"
	}
	if strings.TrimSpace(artifactsDir) == "" {
		artifactsDir = filepath.Dir(sumsPath)
	}

	pub, err := loadEd25519PublicKey(pubSpec)
	if err != nil {
		return fmt.Errorf("load release public key: %w", err)
	}
	sumsRaw, err := os.ReadFile(sumsPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", sumsPath, err)
	}
	sigRaw, err := os.ReadFile(sigPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", sigPath, err)
	}
	sigBytes, err := decodeEd25519Signature(sigRaw)
	if err != nil {
		return fmt.Errorf("decode signature %s: %w", sigPath, err)
	}
	if !ed25519.Verify(pub, sumsRaw, sigBytes) {
		return errors.New("FAIL-CLOSED: Ed25519 signature verification failed for SHA256SUMS.txt")
	}

	verified, err := verifyChecksumManifest(sumsRaw, artifactsDir, allowPartial)
	if err != nil {
		return err
	}
	return printAnyJSON(stdout, map[string]any{
		"valid":          true,
		"algorithm":      "ed25519+sha256",
		"signer_pubkey":  hex.EncodeToString(pub),
		"sums_file":      sumsPath,
		"sig_file":       sigPath,
		"verified_count": len(verified),
		"verified_files": verified,
	})
}

func decodeEd25519Signature(raw []byte) ([]byte, error) {
	if len(raw) == ed25519.SignatureSize {
		return bytes.Clone(raw), nil
	}
	trimmed := strings.TrimSpace(string(raw))
	dec, err := hex.DecodeString(trimmed)
	if err != nil || len(dec) != ed25519.SignatureSize {
		return nil, fmt.Errorf("expected 64 raw bytes or 128 hex chars")
	}
	return dec, nil
}

func verifyChecksumManifest(sumsRaw []byte, dir string, allowPartial bool) ([]string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sumsRaw))
	var verified []string
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return nil, fmt.Errorf("malformed SHA256SUMS line %d", lineNo)
		}
		wantHex := strings.ToLower(fields[0])
		if len(wantHex) != 64 {
			return nil, fmt.Errorf("invalid SHA-256 hex on line %d", lineNo)
		}
		relName := strings.TrimPrefix(fields[1], "*")
		cleanName := filepath.Base(relName)
		if cleanName != relName || strings.Contains(relName, "..") {
			return nil, fmt.Errorf("unsafe artifact filename %q on line %d", relName, lineNo)
		}
		fullPath := filepath.Join(dir, cleanName)
		gotHex, err := sha256FileHex(fullPath)
		if err != nil {
			if os.IsNotExist(err) && allowPartial {
				continue
			}
			return nil, fmt.Errorf("artifact %s: %w", cleanName, err)
		}
		if gotHex != wantHex {
			return nil, fmt.Errorf("FAIL-CLOSED: SHA-256 mismatch for %s (want %s, got %s)", cleanName, wantHex, gotHex)
		}
		verified = append(verified, cleanName)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(verified) == 0 && !allowPartial {
		return nil, errors.New("SHA256SUMS.txt contained no verifiable entries")
	}
	return verified, nil
}

func sha256FileHex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
