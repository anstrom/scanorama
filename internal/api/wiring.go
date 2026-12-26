package api

import (
	"log/slog"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

// wiring holds the repositories and services that more than one handler,
// service or background worker depends on. They are stateless, so each is
// built once in New and shared.
type wiring struct {
	hostRepo      *db.HostRepository
	scanRepo      *db.ScanRepository
	profileRepo   *db.ProfileRepository
	discoveryRepo *db.DiscoveryRepository
	bannerRepo    *db.BannerRepository

	hostSvc    *services.HostService
	scanSvc    *services.ScanService
	networkSvc *services.NetworkService
	hostNames  *services.HostNamer
	ranking    *services.IdentityRanking
}

func newWiring(database *db.DB, logger *slog.Logger) *wiring {
	w := &wiring{
		hostRepo:      db.NewHostRepository(database),
		scanRepo:      db.NewScanRepository(database),
		profileRepo:   db.NewProfileRepository(database),
		discoveryRepo: db.NewDiscoveryRepository(database),
		bannerRepo:    db.NewBannerRepository(database),
		networkSvc:    services.NewNetworkService(database),
	}
	w.hostSvc = services.NewHostService(w.hostRepo, logger)
	w.scanSvc = services.NewScanService(w.scanRepo, logger)
	w.ranking = services.NewIdentityRanking(db.NewSettingsRepository(database), logger)
	w.hostNames = services.NewHostNamer(w.hostRepo, w.ranking)
	return w
}
