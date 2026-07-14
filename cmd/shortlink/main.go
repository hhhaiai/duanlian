package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"shortlink/internal/backup"
	"shortlink/internal/config"
	"shortlink/internal/httpapi"
	"shortlink/internal/store"
)

type command struct {
	name     string
	database string
	output   string
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(os.Args[1:], logger); err != nil {
		logger.Error("shortlink stopped", "error", err)
		os.Exit(1)
	}
}

func run(args []string, logger *slog.Logger) error {
	cmd, err := parseCommand(args)
	if err != nil {
		return err
	}
	if cmd.name == "backup" {
		if err := backup.Create(context.Background(), cmd.database, cmd.output); err != nil {
			return err
		}
		logger.Info("backup created", "output", cmd.output)
		return nil
	}
	return runServer(logger)
}

func parseCommand(args []string) (command, error) {
	if len(args) == 0 {
		return command{name: "serve"}, nil
	}
	switch args[0] {
	case "serve":
		if len(args) != 1 {
			return command{}, fmt.Errorf("serve does not accept arguments")
		}
		return command{name: "serve"}, nil
	case "backup":
		flags := flag.NewFlagSet("backup", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		databaseDefault := os.Getenv("DATABASE_PATH")
		if databaseDefault == "" {
			databaseDefault = "./data/shortlink.db"
		}
		database := flags.String("database", databaseDefault, "source SQLite database")
		output := flags.String("output", "", "new backup database path")
		if err := flags.Parse(args[1:]); err != nil {
			return command{}, fmt.Errorf("parse backup arguments: %w", err)
		}
		if flags.NArg() != 0 {
			return command{}, fmt.Errorf("backup does not accept positional arguments")
		}
		if *output == "" {
			return command{}, fmt.Errorf("backup requires --output")
		}
		return command{name: "backup", database: *database, output: *output}, nil
	default:
		return command{}, fmt.Errorf("unknown command %q; use serve or backup", args[0])
	}
}

func runServer(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	database, err := store.Open(cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer database.Close()
	if err := database.BindLegacyBaseURL(context.Background(), cfg.BaseURL); err != nil {
		return err
	}

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           httpapi.New(cfg, database, rand.Reader, logger),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serveErrors := make(chan error, 1)
	go func() {
		logger.Info("shortlink listening", "address", cfg.ListenAddr, "base_url", cfg.BaseURL)
		serveErrors <- httpServer.ListenAndServe()
	}()

	signalContext, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-serveErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve HTTP: %w", err)
	case <-signalContext.Done():
		logger.Info("shutdown signal received")
	}

	shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownContext); err != nil {
		return fmt.Errorf("shutdown HTTP server: %w", err)
	}
	if err := <-serveErrors; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve HTTP during shutdown: %w", err)
	}
	logger.Info("shortlink shutdown complete")
	return nil
}
