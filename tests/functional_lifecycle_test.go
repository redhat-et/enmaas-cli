//go:build functional

package tests

import (
	"bufio"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

type functionalForward struct {
	server string
	done   chan struct{}
	cancel func()
}

func startFunctionalForward(command *exec.Cmd, cancel func(), timeout time.Duration) (*functionalForward, error) {
	stdout, err := command.StdoutPipe()
	if err != nil {
		cancel()
		return nil, errors.New("could not capture MaaS port-forward readiness")
	}
	if err := command.Start(); err != nil {
		_ = stdout.Close()
		cancel()
		return nil, errors.New("could not start MaaS port-forward")
	}
	forward := &functionalForward{done: make(chan struct{}), cancel: func() { cancel(); _ = stdout.Close() }}
	ports := make(chan string, 1)
	go func() {
		defer close(forward.done)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			address, prefix := strings.CutPrefix(scanner.Text(), "Forwarding from 127.0.0.1:")
			port, suffix := strings.CutSuffix(address, " -> 8080")
			number, err := strconv.Atoi(port)
			if prefix && suffix && err == nil && number > 0 && number <= 65535 {
				select {
				case ports <- strconv.Itoa(number):
				default:
				}
			}
		}
		// Scanner errors can leave a running child writing to an unread pipe.
		cancel()
		_ = command.Wait()
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case port := <-ports:
		if forward.running() {
			forward.server = "http://127.0.0.1:" + port
			return forward, nil
		}
	case <-forward.done:
	case <-timer.C:
		forward.stop()
		return nil, errors.New("timed out waiting for MaaS port-forward to announce its loopback listener")
	}
	forward.stop()
	return nil, errors.New("MaaS port-forward exited before startup was confirmed")
}

func (forward *functionalForward) running() bool {
	select {
	case <-forward.done:
		return false
	default:
		return true
	}
}

func (forward *functionalForward) stop() {
	forward.cancel()
	<-forward.done
}

func (forward *functionalForward) run(run functionalCLI, operation, token string, args ...string) (map[string]any, error) {
	if !forward.running() {
		return nil, errors.New("MaaS port-forward has exited")
	}
	value, err := run(operation, token, args...)
	if !forward.running() {
		// Retain parsed data for reconciliation if creation completed just
		// before the forward stopped. The operation still fails.
		return value, errors.New("MaaS port-forward exited during " + operation)
	}
	return value, err
}

const functionalKeyOwner = "functional-cli@example.com"

func runFunctionalKeyLifecycle(t *testing.T, run functionalCLI, maas, dashboard, name string) (result error) {
	keyCommand := func(operation string, arguments ...string) (map[string]any, error) {
		return run(operation, "", append([]string{"--server", maas, "--username", functionalKeyOwner, "--groups", "GE", "keys"}, arguments...)...)
	}
	var keyID, keyFile string
	confirmed := false
	find := func() (map[string]any, error) {
		const pageSize = 50
		var match map[string]any
		for offset := 0; offset < 10*pageSize; offset += pageSize {
			page, err := keyCommand("list synthetic keys", "list", "--filter-username", functionalKeyOwner,
				"--limit", strconv.Itoa(pageSize), "--offset", strconv.Itoa(offset))
			if err != nil {
				return nil, err
			}
			entries, dataOK := page["data"].([]any)
			more, moreOK := page["has_more"].(bool)
			if !dataOK || !moreOK || (more && len(entries) != pageSize) {
				return nil, errors.New("incomplete synthetic key listing")
			}
			for _, entry := range entries {
				key, ok := entry.(map[string]any)
				if !ok {
					return nil, errors.New("invalid synthetic key listing")
				}
				if key["name"] == name {
					id, _ := key["id"].(string)
					if id == "" || key["username"] != functionalKeyOwner || match != nil {
						return nil, errors.New("synthetic key ownership or identity is ambiguous")
					}
					match = key
				}
			}
			if !more {
				return match, nil
			}
		}
		return nil, errors.New("synthetic key listing exceeded the recovery page limit")
	}
	checkValidity := func(want bool) error {
		value, err := run("validate synthetic key", "", keyValidateArguments(maas, keyFile)...)
		if err != nil {
			return err
		}
		if valid, ok := value["valid"].(bool); !ok || valid != want {
			return fmt.Errorf("validation did not confirm valid=%t", want)
		}
		return nil
	}
	revoke := func() error {
		value, err := keyCommand("revoke synthetic key", "revoke", keyID)
		if err != nil {
			return err
		}
		if value["id"] != keyID || value["status"] != "revoked" {
			return errors.New("revocation response did not confirm the expected ID and status")
		}
		readback, err := keyCommand("read back revoked key", "get", keyID)
		if err != nil {
			return err
		}
		if readback["id"] != keyID || readback["name"] != name ||
			readback["username"] != functionalKeyOwner || readback["status"] != "revoked" {
			return errors.New("metadata did not confirm revocation of the expected synthetic key")
		}
		if keyFile == "" {
			return errors.New("revoked metadata confirmed, but no key value was available to verify invalidity")
		}
		return checkValidity(false)
	}

	// Run before testing.TempDir removes the credential file.
	// Derive the target from an exact unique name and owner before revoking
	// an unconfirmed creation, even if the create response supplied an ID.
	defer func() {
		if confirmed {
			return
		}
		match, err := find()
		if err == nil {
			id, _ := match["id"].(string)
			switch {
			case id == "":
				err = errors.New("no exact match found; creation outcome remains unconfirmed")
			case keyID != "" && keyID != id:
				err = errors.New("creation and listing returned different key IDs")
			default:
				keyID = id
				err = revoke()
			}
		}
		if err != nil {
			result = errors.Join(result, fmt.Errorf("cleanup unconfirmed for synthetic key %s owned by %s: %v. In the approved MaaS context, reconcile that exact name and owner before revoking; check revoked status and explicit invalidity when possible.",
				name, functionalKeyOwner, err))
		}
	}()

	created, err := keyCommand("create synthetic key", "create", "--name", name, "--expires-in", "1h")
	if created["name"] == name {
		keyID, _ = created["id"].(string)
		if key, _ := created["key"].(string); key != "" {
			var fileErr error
			keyFile, fileErr = storeKeyCredentialFile(t.TempDir(), key)
			if fileErr != nil {
				return errors.New("could not store synthetic key for validation")
			}
		}
	}
	if err != nil {
		return err
	}
	if keyID == "" || keyFile == "" {
		return errors.New("creation did not return the expected synthetic name, ID and key")
	}
	if err := checkFunctionalContract(created, "contracts/api-key-create.json", "labels"); err != nil {
		return err
	}
	createdAt, _ := created["createdAt"].(string)
	expiresAt, _ := created["expiresAt"].(string)
	start, startErr := time.Parse(time.RFC3339, createdAt)
	expiry, expiryErr := time.Parse(time.RFC3339, expiresAt)
	if startErr != nil || expiryErr != nil || !expiry.After(start) || expiry.Sub(start) > time.Hour {
		return errors.New("creation did not confirm a positive lifetime of at most one hour")
	}
	if err := checkValidity(true); err != nil {
		return err
	}
	key, _ := created["key"].(string)
	quota, err := run("read synthetic caller quota", key, quotaMeArguments(dashboard)...)
	if err != nil {
		return err
	}
	if err := checkFunctionalContract(quota, "contracts/user-quota.json", "base_usd", "role_budget_usd", "credit_usd",
		"budget_source", "base_tokens", "role_token_budget", "token_credit", "token_source", "token_limit",
		"over_limit_models"); err != nil {
		return err
	}
	if quota["username"] != functionalKeyOwner {
		return errors.New("quota response did not identify the synthetic caller")
	}

	match, err := find()
	if err != nil {
		return err
	}
	if match["id"] != keyID {
		return errors.New("listing did not confirm the created synthetic key")
	}
	fetched, err := keyCommand("get synthetic key metadata", "get", keyID)
	if err != nil {
		return err
	}
	if fetched["id"] != keyID || fetched["name"] != name || fetched["username"] != functionalKeyOwner {
		return errors.New("metadata did not confirm the created synthetic key")
	}
	if err := revoke(); err != nil {
		return err
	}
	confirmed = true
	return nil
}
