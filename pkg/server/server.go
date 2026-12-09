package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/obot-platform/obot/pkg/api/router"
	"github.com/obot-platform/obot/pkg/claudecredentials"
	"github.com/obot-platform/obot/pkg/clauderunner"
	"github.com/obot-platform/obot/pkg/controller"
	"github.com/obot-platform/obot/pkg/services"
	"github.com/rs/cors"
)

func Run(ctx context.Context, c services.Config) error {
	// A Serve failure must stop the same producers as cancellation of the caller.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	servicesCtx, servicesCancel := context.WithCancel(context.Background())
	defer servicesCancel()
	svcs, err := services.New(servicesCtx, c)
	if err != nil {
		return err
	}

	// Router construction migrates the Nanobot session schema. Finish it before
	// controller initialization writes to the same SQLite database to avoid schema locks.
	router, err := router.NewRouter(ctx, svcs)
	if err != nil {
		return err
	}
	// The router is also closed during server shutdown,
	// but we should make sure it's closed on any errors.
	defer router.Close()

	ctrl, err := controller.New(svcs)
	if err != nil {
		return fmt.Errorf("failed to create controller: %v", err)
	}
	if err = ctrl.PreStart(ctx); err != nil {
		return fmt.Errorf("failed to start controller: %v", err)
	}
	if err = ctrl.Start(ctx); err != nil {
		return fmt.Errorf("failed to start controller: %v", err)
	}

	if c.AllowedOrigin == "" {
		c.AllowedOrigin = "*"
	}

	address := fmt.Sprintf("0.0.0.0:%d", c.HTTPListenPort)
	slog.Info("Starting server", "address", address)
	// Credentials must never be allowed. The API server accepts cross-origin requests with a header credential, such
	// as a bearer token, because a browser cannot send one along with Obot's cookies under this policy (see
	// rejectCrossOrigin in pkg/api/server).
	allowEverything := cors.New(cors.Options{
		AllowedOrigins: []string{c.AllowedOrigin},
		AllowedMethods: []string{
			http.MethodHead,
			http.MethodGet,
			http.MethodPost,
			http.MethodPut,
			http.MethodPatch,
			http.MethodDelete,
		},
		AllowedHeaders: []string{"*"},
		ExposedHeaders: []string{"*"},
	})

	s := &http.Server{
		Addr:    address,
		Handler: allowEverything.Handler(router),
	}
	// Shutdown runs this once its listeners are closed, and then waits for active connections. The composite's watch
	// streams reach its components through this server and stay open until their catalogs go idle, so end them here;
	// router.Close, which closes the composite, runs only after Shutdown returns.
	s.RegisterOnShutdown(router.StopCompositeWatches)

	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	defer listener.Close()

	stopOrchestrator := func() {}
	stopCredentials := func() {}
	if svcs.Substrate != nil {
		stopCredentials, err = claudecredentials.StartCredentialProvider(ctx, ":8444", "/run/substrate/credential.pem", "/run/substrate/pod-identity-ca.pem", &claudecredentials.CredentialProvider{Storage: svcs.StorageClient, Gateway: svcs.GatewayClient, ObotURL: svcs.Substrate.Config.ObotURL})
		if err != nil {
			return fmt.Errorf("start Claude egress credentials: %w", err)
		}
		defer stopCredentials()

		stopOrchestrator = clauderunner.ManageOrchestrators(ctx, svcs.GatewayClient, fmt.Sprintf("http://127.0.0.1:%d", c.HTTPListenPort))
		defer stopOrchestrator()
	}

	return serveAndShutdown(ctx, cancel, func() error {
		return s.Serve(listener)
	}, func() {
		// Shutdown services after controller and web server are done.
		defer servicesCancel()

		stopOrchestrator()

		// Wait for controller to release the lease.
		<-svcs.Router.Stopped()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		slog.Info("Shutting down OTel SDK")
		err := svcs.Otel.Shutdown(ctx)
		if err != nil {
			slog.Error("Failed to shutdown OTel SDK", "error", err)
		}

		slog.Info("Shutting down server")
		if err := s.Shutdown(ctx); err != nil {
			slog.Error("Failed to gracefully shutdown server", "error", err)
		}

		slog.Info("Shutting down HTTP router")
		if err := router.Close(); err != nil {
			slog.Error("Failed to gracefully shutdown HTTP router", "error", err)
		}

		// Stop and drain egress handlers before closing the audit persister/database.
		stopCredentials()

		// Share the HTTP/OTel deadline and drain gateway plugins before audit storage closes.
		slog.Info("Shutting down LLM gateway")
		if err := svcs.BifrostEngine.Shutdown(ctx); err != nil {
			slog.Error("Failed to gracefully shutdown LLM gateway", "error", err)
		}

		// Ensure that the audit logs are persisted.
		svcs.AuditLogger.Close()

		slog.Info("Shutting down MCP servers")
		// Shutdown all MCP servers
		svcs.MCPSessionManager.Close()

		// Audit writes get their own budget after request producers have stopped.
		if err := svcs.GatewayClient.Close(); err != nil {
			slog.Error("Failed to close gateway client", "error", err)
		}
		svcs.ProviderDispatcher.Close()
	})
}

func serveAndShutdown(ctx context.Context, cancel context.CancelFunc, serve func() error, shutdown func()) error {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		shutdown()
	})
	defer stop()

	err := serve()

	// AfterFunc owns shutdown exactly once, including its budget. Join it on every return.
	cancel()
	<-done

	if !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}
