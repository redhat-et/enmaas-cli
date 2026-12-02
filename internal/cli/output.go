package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

type checkedOutputWriter struct{ io.Writer }

func (writer checkedOutputWriter) Write(data []byte) (int, error) {
	written, err := writer.Writer.Write(data)
	if err == nil && written != len(data) {
		return written, io.ErrShortWrite
	}
	return written, err
}

func writeJSON(command *cobra.Command, value any) error {
	encoder := json.NewEncoder(checkedOutputWriter{command.OutOrStdout()})
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("encode JSON output: %w", err)
	}
	return nil
}

func writeLines(command *cobra.Command, lines ...string) error {
	writer := checkedOutputWriter{command.OutOrStdout()}
	for _, line := range lines {
		if _, err := io.WriteString(writer, line+"\n"); err != nil {
			return err
		}
	}
	return nil
}
