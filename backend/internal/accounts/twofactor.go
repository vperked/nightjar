package accounts

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

var (
	ErrCode        = errors.New("that code is not right; use the current one from your authenticator app")
	ErrNoPending   = errors.New("start setting up two-factor sign-in first")
	ErrTwoFactorOn = errors.New("two-factor sign-in is already on; turn it off first to use another authenticator")
)

const (
	totpStep      = 30
	recoveryCodes = 10
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func totp(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1_000_000)
}

func TOTP(secret string, t int64) string {
	key, _ := b32.DecodeString(strings.ToUpper(secret))
	return totp(key, t/totpStep)
}

func matchStep(secret, code string, now int64) int64 {
	key, err := b32.DecodeString(secret)
	if err != nil || len(code) != 6 {
		return -1
	}
	for _, d := range []int64{0, -1, 1} {
		step := now/totpStep + d
		if subtle.ConstantTimeCompare([]byte(totp(key, step)), []byte(code)) == 1 {
			return step
		}
	}
	return -1
}

func codeHash(code string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.ReplaceAll(code, "-", ""))))
	return hex.EncodeToString(sum[:])
}

func (a *Accounts) TwoFactor() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.admin != nil && a.admin.TOTP != ""
}

func (a *Accounts) RecoveryLeft() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.admin == nil {
		return 0
	}
	return len(a.admin.Recovery)
}

func (a *Accounts) BeginTwoFactor() (secret, link string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.admin == nil {
		return "", "", ErrNoAdmin
	}
	if a.admin.TOTP != "" {
		return "", "", ErrTwoFactorOn
	}
	raw := make([]byte, 20)
	rand.Read(raw)
	a.pending = b32.EncodeToString(raw)
	label := url.PathEscape("Nightjar:" + a.admin.Username)
	link = "otpauth://totp/" + label + "?" + url.Values{"secret": {a.pending}, "issuer": {"Nightjar"}}.Encode()
	return a.pending, link, nil
}

func (a *Accounts) EnableTwoFactor(password, code, keepToken string) ([]string, error) {
	a.mu.Lock()
	ad := a.admin
	a.mu.Unlock()
	if ad == nil {
		return nil, ErrNoAdmin
	}
	if !checkPassword(ad.Hash, password) {
		return nil, ErrWrongCurrent
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.admin == nil:
		return nil, ErrNoAdmin
	case a.admin.Hash != ad.Hash:
		return nil, ErrWrongCurrent
	case a.admin.TOTP != "":
		return nil, ErrTwoFactorOn
	}
	if a.pending == "" {
		return nil, ErrNoPending
	}
	step := matchStep(a.pending, strings.TrimSpace(code), a.now().Unix())
	if step < 0 {
		return nil, ErrCode
	}
	codes := make([]string, recoveryCodes)
	hashes := make([]string, recoveryCodes)
	for i := range codes {
		b := make([]byte, 5)
		rand.Read(b)
		c := strings.ToLower(hex.EncodeToString(b))
		codes[i] = c[:5] + "-" + c[5:]
		hashes[i] = codeHash(codes[i])
	}
	next := *a.admin
	next.TOTP, next.Recovery, next.LastStep = a.pending, hashes, step
	if err := a.saveLocked(&next); err != nil {
		return nil, err
	}
	a.admin, a.pending = &next, ""
	a.endOthersLocked(keepToken)
	log.Info("Two-factor sign-in turned on")
	return codes, nil
}

func (a *Accounts) CheckCode(code string) error {
	code = strings.TrimSpace(code)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.admin == nil || a.admin.TOTP == "" {
		return nil
	}
	next := *a.admin
	if step := matchStep(next.TOTP, code, a.now().Unix()); step >= 0 {
		if step <= next.LastStep {
			return ErrCode
		}
		next.LastStep = step
	} else if i := slices.Index(next.Recovery, codeHash(code)); i >= 0 && len(code) >= 10 {
		next.Recovery = slices.Delete(slices.Clone(next.Recovery), i, i+1)
		log.Warn("A recovery code was used to sign in", "left", len(next.Recovery))
	} else {
		return ErrCode
	}
	if err := a.saveLocked(&next); err != nil {
		return err
	}
	a.admin = &next
	return nil
}

func (a *Accounts) DisableTwoFactor(password, code, keepToken string) error {
	a.mu.Lock()
	ad := a.admin
	a.mu.Unlock()
	if ad == nil {
		return ErrNoAdmin
	}
	if !checkPassword(ad.Hash, password) {
		return ErrWrongCurrent
	}
	if err := a.CheckCode(code); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	next := *a.admin
	next.TOTP, next.Recovery, next.LastStep = "", nil, 0
	if err := a.saveLocked(&next); err != nil {
		return err
	}
	a.admin = &next
	a.endOthersLocked(keepToken)
	log.Info("Two-factor sign-in turned off")
	return nil
}
