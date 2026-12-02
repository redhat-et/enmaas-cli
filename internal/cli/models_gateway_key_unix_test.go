//go:build unix

package cli_test

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/clitest"
)

func TestModelsGatewayRejectsFIFOWithoutBlocking(t *testing.T) {
	t.Setenv("ENMAAS_TIMEOUT", "5s")
	t.Setenv("ENMAAS_ORIGIN", "")
	t.Setenv("ENMAAS_CA_FILE", "")
	fifo := filepath.Join(t.TempDir(), "recipient.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("create FIFO fixture: %v", err)
	}
	done := make(chan clitest.Result, 1)
	go func() {
		done <- runGatewayCommand("--server", "https://127.0.0.1:1", "--key-file", fifo)
	}()
	select {
	case result := <-done:
		if result.Err == nil || !strings.Contains(result.Err.Error(), "must be a regular file") {
			t.Fatal("FIFO was not rejected before any request")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("credential-file open blocked on a FIFO")
	}
}
