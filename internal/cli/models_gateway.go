package cli

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rcook/enmaas-cli/internal/praxis"
)

const maxRecipientKeyFileBytes = 16 << 10

// Accept one bare bearer token without assuming a MaaS issuer prefix.
var recipientBearerToken = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

// The bundled HTTP/2 transport checks raw substrings in GODEBUG at process
// initialization. Match that behavior, including repeated or malformed
// settings, and remember it even if the environment changes later.
var gatewayHeaderTracingEnabled = func() bool {
	debug := os.Getenv("GODEBUG")
	return strings.Contains(debug, "http2debug=1") || strings.Contains(debug, "http2debug=2")
}()

func newModelsGatewayCommand() *cobra.Command {
	var keyFile string
	command := &cobra.Command{
		Use:   "gateway",
		Short: "List models advertised by an authenticated Praxis gateway",
		Long: "Read an authenticated Praxis gateway's OpenAI model catalog using a recipient inference key file. " +
			"The catalog describes advertised models. Inference authorization is checked separately.",
		Example: "  enmaas models gateway --server https://gateway.example.com --key-file recipient.key --json",
		Args: func(command *cobra.Command, args []string) error {
			// Cobra checks Args before the root pre-run can open any files.
			if gatewayHeaderTracingEnabled {
				return fmt.Errorf("models gateway refuses HTTP/2 debug tracing. Disable it in GODEBUG and retry.")
			}
			return cobra.NoArgs(command, args)
		},
		RunE: func(command *cobra.Command, _ []string) error {
			options := RootOptionsFromCommand(command)
			if !command.Flags().Changed("server") {
				return fmt.Errorf("models gateway requires an explicit --server HTTPS gateway origin")
			}
			// The root pre-run already checks the host, port, userinfo,
			// query and fragment. This route is rooted at the origin.
			server, err := url.Parse(options.Server)
			if err != nil || server.Scheme != "https" || (server.EscapedPath() != "" && server.EscapedPath() != "/") {
				return fmt.Errorf("models gateway requires --server to be an HTTPS gateway origin without a base path")
			}
			if command.Flags().Changed("token") {
				return fmt.Errorf("models gateway accepts only --key-file for credentials")
			}
			if keyFile == "" {
				return fmt.Errorf("models gateway requires --key-file")
			}
			key, err := readRecipientKeyFile(keyFile)
			if err != nil {
				return err
			}

			client := praxis.New(options.Server, key, options.Timeout, caCertPool(command))
			catalog, err := client.Models(command.Context())
			if err != nil {
				return err
			}
			if options.JSON {
				return writeJSON(command, catalog)
			}
			if err := writeLines(command, "ID  OWNER"); err != nil {
				return err
			}
			for _, model := range catalog.Data {
				if err := writeLines(command, model.ID+"  "+model.OwnedBy); err != nil {
					return err
				}
			}
			return nil
		},
	}
	command.Flags().StringVar(&keyFile, "key-file", "", "file containing the recipient inference key")
	return command
}

func readRecipientKeyFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("cannot read recipient --key-file")
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("recipient --key-file must be a regular file")
	}

	// On Unix a path replaced by a FIFO between Stat and OpenFile
	// cannot block the open. Recheck the opened descriptor before reading.
	file, err := os.OpenFile(path, gatewayKeyOpenFlags, 0)
	if err != nil {
		return "", fmt.Errorf("cannot read recipient --key-file")
	}
	defer file.Close()
	return readOpenedRecipientKey(file, info)
}

func readOpenedRecipientKey(file *os.File, expected os.FileInfo) (string, error) {
	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("cannot read recipient --key-file")
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("recipient --key-file must be a regular file")
	}
	if !os.SameFile(expected, info) {
		return "", fmt.Errorf("recipient --key-file changed before it was opened")
	}
	content, err := io.ReadAll(io.LimitReader(file, maxRecipientKeyFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("cannot read recipient --key-file")
	}
	if len(content) > maxRecipientKeyFileBytes {
		return "", fmt.Errorf("recipient --key-file exceeds %d KiB", maxRecipientKeyFileBytes>>10)
	}
	key := strings.TrimSpace(string(content))
	if !recipientBearerToken.MatchString(key) {
		return "", fmt.Errorf("recipient --key-file must contain one nonempty bare inference key")
	}
	return key, nil
}
