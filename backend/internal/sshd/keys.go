package sshd

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

type Key struct {
	Type    string
	Blob    []byte
	Comment string
}

var keyFields = map[string]int{
	"ssh-ed25519":                        2,
	"ssh-rsa":                            3,
	"ecdsa-sha2-nistp256":                3,
	"ecdsa-sha2-nistp384":                3,
	"ecdsa-sha2-nistp521":                3,
	"sk-ssh-ed25519@openssh.com":         3,
	"sk-ecdsa-sha2-nistp256@openssh.com": 4,
}

func (k Key) Fingerprint() string {
	sum := sha256.Sum256(k.Blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

func (k Key) Line() string {
	line := k.Type + " " + base64.StdEncoding.EncodeToString(k.Blob)
	if k.Comment != "" {
		line += " " + k.Comment
	}
	return line
}

func ParseKey(text string) (Key, error) {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return Key{}, errors.New("paste a public key: the one line in the .pub file, starting with ssh-ed25519 or ssh-rsa")
	case strings.Contains(text, "PRIVATE KEY"):
		return Key{}, errors.New("that is a private key, which should never leave your computer; paste the public key instead: the one line in the .pub file next to it, starting with ssh-ed25519 or ssh-rsa")
	case strings.Contains(text, "BEGIN SSH2 PUBLIC KEY"):
		return Key{}, errors.New("that is a key in PuTTY's format; turn it into OpenSSH's with ssh-keygen -i -f key.pub (or PuTTYgen's \"Public key for pasting into OpenSSH\") and paste that line")
	case strings.ContainsAny(text, "\r\n"):
		return Key{}, errors.New("paste one key at a time, on one line")
	}
	fields := strings.Fields(text)
	if _, ok := keyFields[fields[0]]; !ok {
		return Key{}, fmt.Errorf("%q is not a key type this takes; paste a line starting with ssh-ed25519, ssh-rsa or ecdsa-sha2-nistp256", clip(fields[0], 40))
	}
	if len(fields) < 2 {
		return Key{}, errors.New("the key's data is missing after its type; copy the whole line from the .pub file")
	}
	k, err := decode(fields[0], fields[1])
	if err != nil {
		return Key{}, err
	}
	k.Comment = cleanComment(strings.Join(fields[2:], " "))
	return k, nil
}

func decode(typ, data string) (Key, error) {
	blob, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return Key{}, errors.New("the key's data is cut short or changed (it is not valid base64); copy the whole line from the .pub file again")
	}
	parts, ok := lengthPrefixed(blob)
	if !ok || len(parts) == 0 {
		return Key{}, errors.New("the key's data is cut short or changed; copy the whole line from the .pub file again")
	}
	if inner := string(parts[0]); inner != typ {
		return Key{}, fmt.Errorf("the line says %s but its data is a %s key; copy the whole line from the .pub file again", typ, clip(inner, 40))
	}
	if want, known := keyFields[typ]; known && len(parts) != want {
		return Key{}, errors.New("the key's data is cut short or changed; copy the whole line from the .pub file again")
	}
	return Key{Type: typ, Blob: blob}, nil
}

func lengthPrefixed(b []byte) ([][]byte, bool) {
	var parts [][]byte
	for len(b) > 0 {
		if len(b) < 4 {
			return nil, false
		}
		n := binary.BigEndian.Uint32(b)
		b = b[4:]
		if uint64(n) > uint64(len(b)) {
			return nil, false
		}
		parts = append(parts, b[:n])
		b = b[n:]
	}
	return parts, true
}

func cleanComment(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return clip(strings.TrimSpace(s), 200)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func keysIn(b []byte) []Key {
	var keys []Key
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if k, ok := keyOnLine(sc.Text()); ok {
			keys = append(keys, k)
		}
	}
	return keys
}

func keyOnLine(line string) (Key, bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return Key{}, false
	}
	words := splitQuoted(line)
	for i := 0; i+1 < len(words); i++ {
		if k, err := decode(words[i], words[i+1]); err == nil {
			k.Comment = strings.Join(words[i+2:], " ")
			return k, true
		}
	}
	return Key{}, false
}

func splitQuoted(s string) []string {
	var words []string
	var cur strings.Builder
	quoted := false
	for _, r := range s {
		switch {
		case r == '"':
			quoted = !quoted
			cur.WriteRune(r)
		case (r == ' ' || r == '\t') && !quoted:
			if cur.Len() > 0 {
				words = append(words, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		words = append(words, cur.String())
	}
	return words
}
