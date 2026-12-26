package config

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/binary"
	"testing"

	"modemlab/internal/model"
)

func TestSSHKeyWireFormat(t *testing.T) {
	wire := func(kind string, fields ...[]byte) string {
		var raw []byte
		for _, field := range append([][]byte{[]byte(kind)}, fields...) {
			raw = binary.BigEndian.AppendUint32(raw, uint32(len(field)))
			raw = append(raw, field...)
		}
		return kind + " " + base64.StdEncoding.EncodeToString(raw)
	}
	const ed = "ssh-ed25519"
	const sk = "sk-ssh-ed25519@openssh.com"
	key, err := base64.StdEncoding.DecodeString("AAAAC3NzaC1lZDI1NTE5AAAAIJO7vmkqceF6GVAv8IflVkCwI5zzlY4i6AzNa/VgAvQ9")
	if err != nil {
		t.Fatal(err)
	}
	pub := key[len(key)-32:]
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	modulus := append([]byte{0}, priv.N.Bytes()...)
	exponent := []byte{1, 0, 1}
	valid := []string{wire(ed, pub) + " test key", wire(sk, pub, []byte("ssh:")), wire("ssh-rsa", exponent, modulus)}
	bad := []string{
		ed + " !!!!!!!!!!!!!!!!!!!!", ed + " ////////////////////",
		"ssh-rsa" + wire(ed, pub)[len(ed):], wire(ed, pub[:31]), wire(ed, make([]byte, 32)),
		wire(ed, pub, []byte("extra")), wire(sk, pub), wire(sk, pub, nil),
		wire("ssh-rsa", exponent, modulus[1:]), wire("ssh-rsa", []byte{2}, modulus),
		wire("ssh-rsa", exponent, []byte{3}),
	}
	for name, curve := range map[string]ecdh.Curve{"nistp256": ecdh.P256(), "nistp384": ecdh.P384(), "nistp521": ecdh.P521()} {
		key, err := curve.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		kind := "ecdsa-sha2-" + name
		point := key.PublicKey().Bytes()
		valid = append(valid, wire(kind, []byte(name), point))
		bad = append(bad, wire(kind, []byte("other"), point), wire(kind, []byte(name), bytes.Repeat([]byte{4}, len(point))))
	}
	store := NewStore(true)
	cfg := model.SSHConfig{Enabled: true, Port: 22, AuthorizedKeys: valid}
	if err := store.ApplySSH(cfg); err != nil {
		t.Fatal(err)
	}
	for i, line := range bad {
		cfg.AuthorizedKeys = []string{line}
		if _, err := store.PlanSSH(cfg); err == nil {
			t.Errorf("invalid key %d accepted with password login off", i)
		}
		if err := store.ApplySSH(cfg); err == nil {
			t.Errorf("invalid key %d applied", i)
		}
	}
	if got := store.GetSSH().AuthorizedKeys; len(got) != len(valid) || got[0] != valid[0] {
		t.Fatal("rejected write changed authorized keys")
	}
}
