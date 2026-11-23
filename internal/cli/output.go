package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

func writeJSON(command *cobra.Command, value any) error {
	encoder := json.NewEncoder(command.OutOrStdout())
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("encode JSON output: %w", err)
	}
	return nil
}

func writeLines(command *cobra.Command, lines ...string) {
	writer := command.OutOrStdout()
	for _, line := range lines {
		_, _ = io.WriteString(writer, line+"\n")
	}
}
