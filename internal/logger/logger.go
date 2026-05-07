package logger

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

type Logger struct {
	level  Level
	logger *log.Logger
}

var std *Logger

// Init initialises the global logger.
func Init(levelStr, filePath string) error {
	lvl, err := parseLevel(levelStr)
	if err != nil {
		return err
	}

	var out io.Writer = os.Stdout
	if filePath != "" {
		if len(filePath) > 1 && filePath[:2] == "~/" {
			home, _ := os.UserHomeDir()
			filePath = filepath.Join(home, filePath[2:])
		}
		if err := os.MkdirAll(filepath.Dir(filePath), 0755); err != nil {
			return fmt.Errorf("creating log dir: %w", err)
		}
		f, err := os.OpenFile(filePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			return fmt.Errorf("opening log file: %w", err)
		}
		out = io.MultiWriter(os.Stdout, f)
	}

	std = &Logger{
		level:  lvl,
		logger: log.New(out, "", log.LstdFlags),
	}
	return nil
}

func parseLevel(s string) (Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return LevelDebug, nil
	case "info", "":
		return LevelInfo, nil
	case "warn", "warning":
		return LevelWarn, nil
	case "error":
		return LevelError, nil
	default:
		return LevelInfo, fmt.Errorf("unknown log level: %s", s)
	}
}

func get() *Logger {
	if std == nil {
		std = &Logger{level: LevelInfo, logger: log.New(os.Stdout, "", log.LstdFlags)}
	}
	return std
}

func Debugf(format string, args ...any) { get().log(LevelDebug, "DEBUG", format, args...) }
func Infof(format string, args ...any)  { get().log(LevelInfo, "INFO ", format, args...) }
func Warnf(format string, args ...any)  { get().log(LevelWarn, "WARN ", format, args...) }
func Errorf(format string, args ...any) { get().log(LevelError, "ERROR", format, args...) }

func (l *Logger) log(lvl Level, prefix, format string, args ...any) {
	if lvl < l.level {
		return
	}
	l.logger.Printf("["+prefix+"] "+format, args...)
}
