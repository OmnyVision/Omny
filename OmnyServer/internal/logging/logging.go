package logging

import (
	"io"
	"os"

	"github.com/rs/zerolog"

	"omny.dev/pkg/config"
)

// New создаёт zerolog.Logger из переданной конфигурации логирования.
func New(cfg config.Logging) zerolog.Logger {
	var w io.Writer = os.Stdout
	if cfg.Format == "text" {
		w = zerolog.ConsoleWriter{Out: os.Stdout}
	}

	level := zerolog.InfoLevel
	switch cfg.Level {
	case "trace":
		level = zerolog.TraceLevel
	case "debug":
		level = zerolog.DebugLevel
	case "warn":
		level = zerolog.WarnLevel
	case "error":
		level = zerolog.ErrorLevel
	}

	return zerolog.New(w).With().Timestamp().Logger().Level(level)
}
