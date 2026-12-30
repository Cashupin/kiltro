package services

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMissingCASettings(t *testing.T) {
	ini := filepath.Join(t.TempDir(), "php.ini")
	for text, want := range map[string]int{
		";curl.cainfo =\n;openssl.cafile=\n":                               2, // como viene de fábrica
		"curl.cainfo =\r\nopenssl.cafile=\"\"\r\n":                         2, // definidos pero vacíos
		"curl.cainfo = \"C:\\x\\ca.pem\"\r\n;openssl.cafile=\r\n":          1,
		"curl.cainfo = C:\\ca.pem\r\nopenssl.cafile=\"C:\\x\\ca.pem\"\r\n": 0, // los del usuario se respetan
	} {
		if err := os.WriteFile(ini, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := missingCASettings(ini); len(got) != want {
			t.Errorf("%q: faltan %v, se esperaban %d", text, got, want)
		}
	}
}
