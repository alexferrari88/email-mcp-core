package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/alexferrari88/email-mcp-core/internal/config"
	"github.com/alexferrari88/email-mcp-core/internal/mail"
	"github.com/alexferrari88/email-mcp-core/internal/server"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "Usage: email-mcp-core {stdio|serve|doctor|version} [-config PATH] [doctor: -connect]")
}

func buildVersion() string {
	if version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return version
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		usage()
		return errors.New("a command is required")
	}
	command := args[0]
	switch command {
	case "version", "--version":
		if len(args) != 1 {
			return errors.New("version takes no arguments")
		}
		fmt.Println(buildVersion())
		return nil
	case "help", "-h", "--help":
		usage()
		return nil
	case "stdio", "serve", "doctor":
	default:
		usage()
		return errors.New("unknown command")
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = usage
	path := flags.String("config", os.Getenv("EMAIL_MCP_CONFIG"), "configuration file")
	var connect bool
	if command == "doctor" {
		flags.BoolVar(&connect, "connect", false, "test configured IMAP and SMTP connectivity and credentials")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return errors.New("invalid arguments")
	}
	if flags.NArg() != 0 || *path == "" {
		return errors.New("set -config PATH or EMAIL_MCP_CONFIG")
	}
	mode := config.Stdio
	switch command {
	case "serve":
		mode = config.Serve
	case "doctor":
		mode = config.Doctor
	}
	cfg, err := config.Load(*path, mode)
	if err != nil {
		return err
	}

	switch command {
	case "doctor":
		return doctor(ctx, cfg, connect)
	case "stdio":
		err := server.NewTools(cfg, buildVersion()).Run(ctx, &mcp.StdioTransport{MaxLineLength: config.MaxRequestBytes})
		if err != nil && ctx.Err() == nil {
			return errors.New("stdio session ended with a protocol error")
		}
		return nil
	default:
		return serve(ctx, cfg)
	}
}

func doctor(ctx context.Context, cfg config.Config, connect bool) error {
	fmt.Fprintln(os.Stderr, "Configuration OK")
	if !connect {
		return nil
	}
	var failed bool
	service := mail.Service{}
	for _, box := range cfg.Mailboxes {
		operationCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.Limits.OperationSeconds)*time.Second)
		err := service.Doctor(operationCtx, box.Account, box.HasSMTP)
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %s\n", box.Account.ID, mail.PublicError(err))
			failed = true
		} else {
			fmt.Fprintf(os.Stderr, "%s: mail connectivity, TLS and authentication OK\n", box.Account.ID)
		}
	}
	if failed {
		return errors.New("one or more connectivity checks failed")
	}
	return nil
}

func serve(ctx context.Context, cfg config.Config) error {
	handler, err := server.NewHTTP(ctx, cfg, server.NewTools(cfg, buildVersion()))
	if err != nil {
		return err
	}
	s := &http.Server{
		Addr: cfg.HTTP.Listen, Handler: handler,
		ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second,
		WriteTimeout:   (time.Duration(cfg.Limits.OperationSeconds) + 20) * time.Second,
		MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0),
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	}
	listener, err := net.Listen("tcp", cfg.HTTP.Listen)
	if err != nil {
		return errors.New("cannot bind the configured HTTP listener")
	}
	defer listener.Close()
	serveErr := make(chan error, 1)
	go func() {
		if cfg.HTTP.TLSCertFile != "" {
			serveErr <- s.ServeTLS(listener, cfg.HTTP.TLSCertFile, cfg.HTTP.TLSKeyFile)
		} else {
			serveErr <- s.Serve(listener)
		}
	}()
	fmt.Fprintln(os.Stderr, "email-mcp-core serving /mcp")
	select {
	case err = <-serveErr:
	case <-ctx.Done():
		grace := (time.Duration(cfg.Limits.OperationSeconds) + 5) * time.Second
		shutdown, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		if s.Shutdown(shutdown) != nil {
			_ = s.Close()
		}
		err = <-serveErr
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return errors.New("HTTP service failed; check listener and TLS certificate/key configuration")
	}
	return nil
}
