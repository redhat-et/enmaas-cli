package cli

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/rcook/enmaas-cli/internal/httpapi"
)

const (
	defaultTimeout = 30 * time.Second
	defaultServer  = "http://localhost:8080"
)

type RootOptions struct {
	Server   string
	Token    string
	Username string
	Groups   []string
	Tenant   string
	Origin   string
	CAFile   string
	Timeout  time.Duration
	JSON     bool
	Color    string

	// timeoutEnvironmentError records a malformed ENMAAS_TIMEOUT value so
	// that PersistentPreRunE can reject it when the environment value is the
	// effective configuration, instead of silently falling back to default.
	timeoutEnvironmentError error
}

func NewRootOptions() *RootOptions {
	return &RootOptions{
		Server:  defaultServer,
		Timeout: defaultTimeout,
		Color:   "auto",
	}
}

func (options *RootOptions) LoadEnvironment() {
	if value := strings.TrimSpace(os.Getenv("ENMAAS_SERVER")); value != "" {
		options.Server = value
	}
	if value := strings.TrimSpace(os.Getenv("ENMAAS_TOKEN")); value != "" {
		options.Token = value
	}
	if value := strings.TrimSpace(os.Getenv("ENMAAS_USERNAME")); value != "" {
		options.Username = value
	}
	if value := strings.TrimSpace(os.Getenv("ENMAAS_GROUPS")); value != "" {
		options.Groups = strings.Split(value, ",")
	}
	if value := strings.TrimSpace(os.Getenv("ENMAAS_TENANT")); value != "" {
		options.Tenant = value
	}
	// ENMAAS_ORIGIN is preserved verbatim, unlike the other variables: the
	// server compares the Origin header byte-for-byte, so a value with
	// surrounding whitespace must fail validation rather than be trimmed.
	if value := os.Getenv("ENMAAS_ORIGIN"); value != "" {
		options.Origin = value
	}
	// ENMAAS_CA_FILE is preserved verbatim for the same reason: a padded
	// path must fail to load rather than be silently trimmed.
	if value := os.Getenv("ENMAAS_CA_FILE"); value != "" {
		options.CAFile = value
	}
	if value := strings.TrimSpace(os.Getenv("ENMAAS_TIMEOUT")); value != "" {
		duration, err := time.ParseDuration(value)
		if err != nil {
			options.timeoutEnvironmentError = fmt.Errorf("invalid ENMAAS_TIMEOUT %q: %w", value, err)
		} else {
			options.Timeout = duration
		}
	}
}

// cliVersion is the version reported by --version. It defaults to the
// current development version and can be overridden at link time when
// packaging a versioned candidate:
//
//	go build -ldflags "-X github.com/rcook/enmaas-cli/internal/cli.cliVersion=1.2.3"
//
// Git revision and working-tree state remain available through Go's
// standard build metadata and are not duplicated here.
var cliVersion = "0.1.0"

func NewRootCommand(stdout, stderr io.Writer) *cobra.Command {
	options := NewRootOptions()
	options.LoadEnvironment()

	command := &cobra.Command{
		Use:   "enmaas",
		Short: "Manage EnMaaS API resources",
		Long: "enmaas is a command-line client for EnMaaS API keys and PriceTag metering.\n" +
			"Use the focused command groups to manage keys, usage, models, and policy.",
		Example: "  enmaas --server https://dashboard.example.com health\n" +
			"  enmaas --server https://dashboard.example.com --json models list",
		Version:       cliVersion,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			resolved := RootOptionsFromCommand(cmd)
			if resolved.Server == "" {
				return errors.New("--server or ENMAAS_SERVER is required")
			}
			if err := validateServiceURL(resolved.Server); err != nil {
				return fmt.Errorf("--server or ENMAAS_SERVER: %w", err)
			}
			if resolved.Timeout <= 0 {
				return errors.New("--timeout or ENMAAS_TIMEOUT must be greater than zero")
			}
			if resolved.timeoutEnvironmentError != nil && !cmd.Flags().Changed("timeout") {
				return resolved.timeoutEnvironmentError
			}
			switch resolved.Color {
			case "auto", "always", "never":
			default:
				return fmt.Errorf("invalid --color value %q: use auto, always, or never", resolved.Color)
			}
			if err := validateOrigin(resolved.Origin); err != nil {
				return err
			}
			// Load and validate the configured CA file before any command
			// runs so that invalid trust configuration fails even when TLS
			// would not be exercised. The pool is stored on the command
			// context and shared by every HTTP client this invocation
			// constructs.
			pool, err := httpapi.LoadCACertPool(resolved.CAFile)
			if err != nil {
				return err
			}
			if pool != nil {
				cmd.SetContext(context.WithValue(cmd.Context(), caCertPoolContextKey{}, pool))
			}
			return nil
		},
	}

	flags := command.PersistentFlags()
	flags.StringVar(&options.Server, "server", options.Server, "EnMaaS API server URL")
	flags.StringVar(&options.Token, "token", options.Token, "EnMaaS API bearer token")
	flags.StringVar(&options.Username, "username", options.Username, "trusted caller identity sent as X-MaaS-Username")
	flags.StringSliceVar(&options.Groups, "groups", options.Groups, "caller groups sent as X-MaaS-Group")
	flags.StringVar(&options.Tenant, "tenant", options.Tenant, "tenant sent as X-MaaS-Tenant")
	flags.StringVar(&options.Origin, "origin", options.Origin, "public management origin sent as the Origin header on session-authenticated requests")
	flags.StringVar(&options.CAFile, "ca-file", options.CAFile, "PEM file of certificate authorities that supplement system trust")
	flags.DurationVar(&options.Timeout, "timeout", options.Timeout, "API request timeout")
	flags.BoolVar(&options.JSON, "json", false, "output stable JSON")
	flags.StringVar(&options.Color, "color", options.Color, "when to emit ANSI color: auto, always, or never")

	// Hide environment-derived defaults for sensitive values from help
	// output. For the server, show the built-in default instead of the
	// operator's configured endpoint. Runtime resolution is unaffected —
	// RootOptionsFromCommand re-reads the environment and overlays only
	// explicitly changed flags.
	flags.Lookup("token").DefValue = ""
	flags.Lookup("origin").DefValue = ""
	flags.Lookup("server").DefValue = defaultServer

	command.SetOut(stdout)
	command.SetErr(stderr)
	command.AddCommand(
		newHealthCommand(),
		newReadyCommand(),
		newKeysCommand(),
		newUsageCommand(),
		newModelsCommand(),
		newPolicyCommand(),
		newUsersCommand(),
		newQuotaCommand(),
	)
	return command
}

func RootOptionsFromCommand(command *cobra.Command) *RootOptions {
	options := NewRootOptions()
	options.LoadEnvironment()

	flags := command.Flags()
	if flags.Changed("server") {
		options.Server, _ = flags.GetString("server")
	}
	if flags.Changed("token") {
		options.Token, _ = flags.GetString("token")
	}
	if flags.Changed("username") {
		options.Username, _ = flags.GetString("username")
	}
	if flags.Changed("groups") {
		options.Groups, _ = flags.GetStringSlice("groups")
	}
	if flags.Changed("tenant") {
		options.Tenant, _ = flags.GetString("tenant")
	}
	if flags.Changed("origin") {
		options.Origin, _ = flags.GetString("origin")
	}
	if flags.Changed("ca-file") {
		options.CAFile, _ = flags.GetString("ca-file")
	}
	if flags.Changed("timeout") {
		options.Timeout, _ = flags.GetDuration("timeout")
	}
	if flags.Changed("json") {
		options.JSON, _ = flags.GetBool("json")
	}
	if flags.Changed("color") {
		options.Color, _ = flags.GetString("color")
	}
	return options
}

func validateServiceURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Hostname() == "" || parsed.User != nil || strings.ContainsAny(value, "?#") {
		return errors.New("expected an HTTP or HTTPS service URL without credentials, a query, or a fragment")
	}
	// The host must use the same syntax as a validated origin: a DNS name,
	// an IPv4 address, or a bracketed IPv6 literal. url.Parse accepts any
	// bracketed content as a host, and leaves ambiguous multi-colon hosts
	// such as example.test:bad:8080 partially in Hostname() with the port
	// taken after the last colon, so both shapes reach this check unvalidated.
	host := parsed.Host
	hostname := parsed.Hostname()
	if strings.HasPrefix(host, "[") {
		if !validIPv6Literal(hostname) {
			return errInvalidServiceHost
		}
	} else if !validHostname(hostname) {
		return errInvalidServiceHost
	}
	if port := parsed.Port(); port != "" || strings.HasSuffix(parsed.Host, ":") {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return errors.New("service URL port must be between 1 and 65535")
		}
	}
	return nil
}

// errInvalidServiceHost rejects malformed service URL hosts. Like the other
// validation errors it never echoes the supplied value: a configured URL
// can carry embedded credentials in its path or user information.
var errInvalidServiceHost = errors.New("service URL host must be a DNS name, an IPv4 address, or a bracketed IPv6 address")

var errInvalidOrigin = errors.New("invalid --origin value: use an http(s) origin such as https://gateway.example.com:8443 without a path, query, fragment, or user info")

// validateOrigin checks that value is an http(s) origin: a supported scheme,
// a syntactically valid host, and an optional port between 1 and 65535, with
// nothing else. Hosts must be ASCII DNS names (labels of at most 63
// characters with no leading or trailing hyphens, at most 253 characters in
// total, no terminal dot, punycode accepted) or IPv4 addresses in plain
// syntax, and IPv6 addresses must use bracketed IPv6 syntax. Empty query or
// fragment delimiters, whitespace, control characters, user information,
// paths, and ambiguous all-numeric hostnames that are not valid IPv4 are
// rejected. Validation is syntactic only: no DNS resolution and no network
// activity. Valid values are preserved verbatim by the caller because
// servers that enforce same-origin checks compare the Origin header exactly
// against the configured management origin. The error never echoes the
// supplied value.
func validateOrigin(value string) error {
	if value == "" {
		return nil
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return errInvalidOrigin
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errInvalidOrigin
	}
	if strings.ContainsAny(value, "?#") {
		return errInvalidOrigin
	}
	host := parsed.Host
	hostname := parsed.Hostname()
	if parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return errInvalidOrigin
	}
	if strings.HasSuffix(host, ":") {
		return errInvalidOrigin
	}
	if strings.HasPrefix(host, "[") {
		if !validIPv6Literal(hostname) {
			return errInvalidOrigin
		}
	} else if !validHostname(hostname) {
		return errInvalidOrigin
	}
	if port := parsed.Port(); port != "" {
		if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
			return errInvalidOrigin
		}
	}
	return nil
}

// validHostname reports whether hostname is a syntactically valid host for
// an http(s) origin: ASCII DNS labels of at most 63 characters separated by
// single dots, each containing only letters, digits, and interior hyphens,
// with at most 253 characters in total and no terminal dot. Names consisting
// solely of digits and dots are interpreted as IPv4 addresses, as HTTP user
// agents interpret them, and must use valid IPv4 syntax. Internationalised
// names must already be encoded as ASCII punycode.
func validHostname(hostname string) bool {
	if len(hostname) == 0 || len(hostname) > 253 {
		return false
	}
	numeric := true
	for index := 0; index < len(hostname); index++ {
		character := hostname[index]
		if character != '.' && (character < '0' || character > '9') {
			numeric = false
			break
		}
	}
	if numeric {
		address := net.ParseIP(hostname)
		return address != nil && address.To4() != nil
	}
	for _, label := range strings.Split(hostname, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		for index := 0; index < len(label); index++ {
			character := label[index]
			switch {
			case character >= 'a' && character <= 'z',
				character >= 'A' && character <= 'Z',
				character >= '0' && character <= '9':
			case character == '-':
				if index == 0 || index == len(label)-1 {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

type caCertPoolContextKey struct{}

// caCertPool returns the certificate pool that PersistentPreRunE loaded and
// validated from the configured CA file, or nil when no CA file is set. The
// pool is loaded once per invocation and shared by every HTTP client the
// command constructs.
func caCertPool(command *cobra.Command) *x509.CertPool {
	pool, _ := command.Context().Value(caCertPoolContextKey{}).(*x509.CertPool)
	return pool
}

// validIPv6Literal reports whether hostname is a valid IPv6 address for a
// bracketed origin host. Brackets accept IPv6 only: an IPv4 literal such as
// [127.0.0.1] and IPv4-mapped IPv6 forms are invalid bracket syntax, and
// zone-scoped addresses are interface-local and can never match a
// configured management origin.
func validIPv6Literal(hostname string) bool {
	address := net.ParseIP(hostname)
	return address != nil && address.To4() == nil
}
