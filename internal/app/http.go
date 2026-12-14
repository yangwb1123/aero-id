package app

import (
	"context"
	"fmt"
	"net"
	"net/http"

	"github.com/aero/aero-id/internal/config"
)

func reserveTransports(ctx context.Context, cfg *config.Config) (net.Listener, net.Listener, error) {
	var binder net.ListenConfig
	var grpcListener net.Listener
	if servesBusinessAPI(cfg) {
		grpcAddr := fmt.Sprintf("%s:%d", cfg.Server.GRPC.Host, cfg.Server.GRPC.Port)
		listener, err := binder.Listen(ctx, "tcp", grpcAddr)
		if err != nil {
			return nil, nil, fmt.Errorf("grpc listen on %s: %w", grpcAddr, err)
		}
		grpcListener = listener
	}
	httpAddr := fmt.Sprintf("%s:%d", cfg.Server.HTTP.Host, cfg.Server.HTTP.Port)
	httpListener, err := binder.Listen(ctx, "tcp", httpAddr)
	if err != nil {
		if grpcListener != nil {
			_ = grpcListener.Close()
		}
		return nil, nil, fmt.Errorf("http listen on %s: %w", httpAddr, err)
	}
	return httpListener, grpcListener, nil
}

func buildHTTPServer(cfg *config.Config, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              fmt.Sprintf("%s:%d", cfg.Server.HTTP.Host, cfg.Server.HTTP.Port),
		Handler:           handler,
		ReadTimeout:       cfg.Server.HTTP.ReadTimeout,
		ReadHeaderTimeout: cfg.Server.HTTP.ReadHeaderTimeout,
		WriteTimeout:      cfg.Server.HTTP.WriteTimeout,
	}
}
