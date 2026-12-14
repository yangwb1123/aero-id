package app

import (
	"net/http"

	"github.com/aero/aero-id/internal/config"
	httpapi "github.com/aero/aero-id/internal/handler/http"
)

func servesBusinessAPI(cfg *config.Config) bool {
	return cfg.App.NodeRole != config.NodeRoleWorker
}

func runsControlPlaneWorkers(cfg *config.Config) bool {
	return cfg.App.NodeRole != config.NodeRoleAPI
}

func buildRoleRouter(deps routerDependencies) http.Handler {
	if servesBusinessAPI(deps.cfg) {
		return buildRouter(deps)
	}
	return httpapi.NewRouter(deps.log, httpapi.RouterConfig{
		Metrics: deps.metricsReg, RequestTimeout: deps.cfg.Server.HTTP.RequestTimeout,
		SampleRatio: deps.cfg.Log.SampleRatio, Degradation: deps.workers.degradationState,
	}, deps.tokenValidator, deps.workers.health)
}
