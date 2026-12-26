//go:build (!linux && !darwin) || android || ios

package cli

import (
	"context"
	"errors"
	"io"
	"os"
)

func runUpdate(_ context.Context, _ *os.File, _ io.Writer) error {
	return errors.New("a atualização da CLI está disponível em Linux e macOS")
}
