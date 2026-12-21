package assetbuilder

import (
	"crypto/rsa"
	"embed"
	"fmt"
	"io/fs"
	"path"
)

// Official Alpine Linux release RSA public keys from alpine-keys for x86_64 and aarch64.
//
//go:embed keys/*.rsa.pub
var embeddedAlpineKeys embed.FS

// DefaultAlpineKeys returns the parsed official Alpine Linux RSA release signing keys
// embedded from pkg/assetbuilder/keys/*.rsa.pub.
func DefaultAlpineKeys() (map[string]*rsa.PublicKey, error) {
	entries, err := fs.ReadDir(embeddedAlpineKeys, "keys")
	if err != nil {
		return nil, fmt.Errorf("read embedded Alpine keys: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		raw, err := fs.ReadFile(embeddedAlpineKeys, path.Join("keys", entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read embedded Alpine key %s: %w", entry.Name(), err)
		}
		pub, err := parseRSAPublicKeyPEM(raw)
		if err != nil {
			return nil, fmt.Errorf("parse embedded Alpine key %s: %w", entry.Name(), err)
		}
		keys[entry.Name()] = pub
	}
	return keys, nil
}
