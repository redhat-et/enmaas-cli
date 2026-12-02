package cli

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReadRecipientKeyFileIdentity(t *testing.T) {
	const recipient = "synthetic-intended-recipient-key"
	dir := t.TempDir()
	selected, substitute := filepath.Join(dir, "selected"), filepath.Join(dir, "substitute")
	for name, value := range map[string]string{
		selected:   recipient + "\n",
		substitute: "synthetic-other-recipient-key",
	} {
		if err := os.WriteFile(name, []byte(value), 0o600); err != nil {
			t.Fatal("could not create key fixture")
		}
	}

	t.Run("same regular file", func(t *testing.T) {
		key, err := readRecipientKeyFile(selected)
		if key != recipient || err != nil {
			t.Fatal("could not read the intended key file")
		}
	})

	t.Run("stable symlink", func(t *testing.T) {
		link := filepath.Join(dir, "stable-link")
		if err := os.Symlink(selected, link); err != nil {
			if runtime.GOOS == "windows" {
				t.Skip("this Windows test account cannot create symlinks")
			}
			t.Fatalf("create symlink fixture: %v", err)
		}
		key, err := readRecipientKeyFile(link)
		if key != recipient || err != nil {
			t.Fatal("stable symlink to the intended regular file was not accepted")
		}
	})

	t.Run("different regular file", func(t *testing.T) {
		expected, err := os.Stat(selected)
		if err != nil {
			t.Fatalf("stat selected fixture: %v", err)
		}
		file, err := os.Open(substitute)
		if err != nil {
			t.Fatalf("open substitute fixture: %v", err)
		}
		defer file.Close()
		key, err := readOpenedRecipientKey(file, expected)
		if key != "" || err == nil || err.Error() != "recipient --key-file changed before it was opened" {
			t.Fatal("opened file did not fail identity validation")
		}
		if offset, err := file.Seek(0, io.SeekCurrent); err != nil || offset != 0 {
			t.Fatal("substitute file was read before identity validation")
		}
	})

	t.Run("non-regular opened descriptor", func(t *testing.T) {
		expected, err := os.Stat(selected)
		if err != nil {
			t.Fatalf("stat selected fixture: %v", err)
		}
		file, err := os.Open(dir)
		if err != nil {
			t.Fatalf("open directory fixture: %v", err)
		}
		defer file.Close()
		key, err := readOpenedRecipientKey(file, expected)
		if key != "" || err == nil || err.Error() != "recipient --key-file must be a regular file" {
			t.Fatal("descriptor did not fail regular-file validation")
		}
	})
}
