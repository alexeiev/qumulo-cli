//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultProfileRequiresPrivateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "qumulo-cli")
	file := filepath.Join(dir, "config.json")
	if err := saveProfile(file, true, map[string]string{hostKey: "saved.example"}); err != nil {
		t.Fatal(err)
	}
	if _, err := loadProfile(file, true); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := loadProfile(file, true); err == nil || !strings.Contains(err.Error(), "chmod 700") {
		t.Fatalf("leitura em diretório padrão público: %v", err)
	}
	if err := saveProfile(file, true, map[string]string{hostKey: "updated.example"}); err == nil ||
		!strings.Contains(err.Error(), "chmod 700") {
		t.Fatalf("gravação em diretório padrão público: %v", err)
	}
	profile, err := loadProfile(file, false)
	if err != nil || profile[hostKey] != "saved.example" {
		t.Fatalf("perfil explícito: %#v, %v", profile, err)
	}
}
