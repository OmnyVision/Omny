package snmp

import (
	"testing"

	"github.com/gosnmp/gosnmp"
)

func TestVersion(t *testing.T) {
	cases := map[string]gosnmp.SnmpVersion{
		"v1":  gosnmp.Version1,
		"v2c": gosnmp.Version2c,
		"v3":  gosnmp.Version3,
		"":    gosnmp.Version2c,
		"x":   gosnmp.Version2c,
	}
	for in, want := range cases {
		if got := version(in); got != want {
			t.Errorf("version(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestAuthProto(t *testing.T) {
	if authProto("MD5") != gosnmp.MD5 {
		t.Error("MD5")
	}
	if authProto("SHA256") != gosnmp.SHA256 {
		t.Error("SHA256")
	}
	if authProto("") != gosnmp.SHA {
		t.Error("default SHA")
	}
}

func TestPrivProto(t *testing.T) {
	if privProto("AES") != gosnmp.AES {
		t.Error("AES")
	}
	if privProto("") != gosnmp.DES {
		t.Error("default DES")
	}
}

func TestValueString(t *testing.T) {
	if got := valueString(gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte("up")}); got != "up" {
		t.Errorf("octet = %q", got)
	}
	if got := valueString(gosnmp.SnmpPDU{Type: gosnmp.Integer, Value: 42}); got != "42" {
		t.Errorf("int = %q", got)
	}
}
