package accounts

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

// A device cookie marks a browser that has signed in to an account before, so per-account sign-in
// limits slow strangers without locking out the owner. It is not a credential. It is signed per
// account (role and creation time), so a recreated account doesn't recognise old browsers.

// deviceKey is the meta key holding the secret that signs device cookies.
const deviceKey = "auth.device_key"

// NewDevice returns a device cookie for a browser that just signed in as who.
func (a *Accounts) NewDevice(who Who) string {
	b := make([]byte, 16)
	rand.Read(b)
	nonce := base64.RawURLEncoding.EncodeToString(b)
	return nonce + "." + a.deviceMAC(nonce, a.accountTag(who.Role, who.Username))
}

// Device reports whether token is a device cookie given to a browser signed in to the account that
// username reaches, and returns an id for that browser. A name the admin has is the admin's.
func (a *Accounts) Device(token, username string) (id string, ok bool) {
	nonce, mac, found := strings.Cut(token, ".")
	if !found || nonce == "" || len(nonce) > 64 {
		return "", false
	}
	role := RoleViewer
	if a.isAdminName(username) {
		role = RoleAdmin
	}
	if !hmac.Equal([]byte(mac), []byte(a.deviceMAC(nonce, a.accountTag(role, username)))) {
		return "", false
	}
	return nonce, true
}

func (a *Accounts) isAdminName(username string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.admin != nil && strings.EqualFold(strings.TrimSpace(username), a.admin.Username)
}

// accountTag names an account for device cookies by its role, creation time and name. A name no
// account of that role has gets a tag of its own.
func (a *Accounts) accountTag(role Role, username string) string {
	name := strings.ToLower(strings.TrimSpace(username))
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case role == RoleAdmin && a.admin != nil && strings.EqualFold(name, a.admin.Username):
		return fmt.Sprintf("admin\x00%.0f\x00%s", a.admin.Created, name)
	case role == RoleViewer:
		if i := a.viewerIndexLocked(name); i >= 0 {
			return fmt.Sprintf("viewer\x00%.0f\x00%s", a.viewers[i].Created, name)
		}
	}
	return "none\x00" + name
}

func (a *Accounts) deviceMAC(nonce, tag string) string {
	m := hmac.New(sha256.New, a.deviceSecret())
	m.Write([]byte(nonce + "\x00" + tag))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// deviceSecret is the key device cookies are signed with, made on first use and kept so browsers
// stay known across restarts.
func (a *Accounts) deviceSecret() []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.device != nil {
		return a.device
	}
	if raw, err := hex.DecodeString(a.store.Meta(deviceKey)); err == nil && len(raw) == 32 {
		a.device = raw
		return raw
	}
	b := make([]byte, 32)
	rand.Read(b)
	// Not kept: browsers are then only known until the next restart.
	if err := a.store.SetMeta(deviceKey, hex.EncodeToString(b)); err != nil {
		log.Warn("Could not keep the device cookie key", "err", err)
	}
	a.device = b
	return b
}
