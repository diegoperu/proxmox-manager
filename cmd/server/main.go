package main

import (
	"bytes"
	"context"
	"embed"
	"io/fs"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"proxmox-manager/internal/auth"
	"proxmox-manager/internal/config"
	"proxmox-manager/internal/handlers"
	"proxmox-manager/internal/history"
	"proxmox-manager/internal/ipmi"
	"proxmox-manager/internal/nodessh"
	"proxmox-manager/internal/secretbox"
	"proxmox-manager/internal/snippetsync"
	pmgrscripts "proxmox-manager/tools/pmgr-scripts"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
)

// web/ lives in the same directory as main.go — Go embed requires this.
// web/static holds vendored third-party libraries and fonts (see web/static/THIRD_PARTY.md);
// the application frontend itself stays the single file web/templates/index.html.
//
//go:embed web/templates/index.html web/static
var staticFiles embed.FS

func main() {
	// `proxmox-manager user ...`: account management from the command line (D141), then exit.
	if len(os.Args) > 1 && os.Args[1] == "user" {
		if err := runUserCommand(os.Args[2:], os.Stdout); err != nil {
			log.SetFlags(0)
			log.Fatal(err)
		}
		return
	}
	if err := config.Load(); err != nil {
		log.Fatalf("config: %v", err)
	}
	cfg := config.Get()
	for _, warning := range startupWarnings(cfg) {
		log.Print(warning)
	}

	proxies, err := auth.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	// Accounts (voce 20). With no account yet a one-time setup code goes to the log (journal) only (D145).
	accounts, err := auth.Open(cfg.DBPath, cfg.AuthKeyFile(), func(code string) {
		log.Printf("CONFIGURAZIONE INIZIALE: nessun utente. Codice monouso per la configurazione dal web, valido 1 ora: %s (oppure: proxmox-manager user add <nome> --role admin)", code)
	})
	if err != nil {
		log.Fatalf("accounts: %v", err)
	}
	defer accounts.Close()
	go func() {
		for range time.Tick(time.Hour) {
			if err := accounts.PruneSessions(); err != nil {
				log.Printf("accounts: prune sessions: %v", err)
			}
			if err := accounts.PruneAudit(); err != nil {
				log.Printf("accounts: prune action log: %v", err)
			}
		}
	}()
	authH := &auth.Handlers{Store: accounts, Proxies: proxies, Audit: func(r *http.Request, user, event, outcome string) {
		if err := accounts.AddAudit(auth.AuditEntry{User: user, IP: auth.ClientIP(r, proxies), Action: event, Detail: outcome}); err != nil {
			log.Printf("accounts: action log: %v", err)
		}
	}}

	h := handlers.New()
	h.SetTaskAttribution(accounts.AuditByUPID)
	h.SetNodeSSH(nodessh.New(config.Get().SSHDirectory()))
	ipmiBox, err := newIPMIBox(cfg.AuthKeyFile())
	if err != nil {
		log.Fatalf("ipmi: %v", err)
	}
	h.SetIPMI(ipmi.NewTool(), ipmiBox)
	h.SetSnippetBuilder(snippetsync.NewBuilder(pmgrscripts.FS))

	// Daily inventory snapshot for the reports (D28): counts and assignments only.
	hist, err := history.New(cfg.DBPath)
	if err != nil {
		log.Fatalf("history db: %v", err)
	}
	defer hist.Close()
	h.SetHistory(hist)
	handlers.StartSnapshots(context.Background(), hist)
	// GPU usage sampling (ROADMAP 4): runs only when config gpu_usage is true.
	handlers.StartGPUUse(context.Background(), hist)
	// Daily VM usage history from the RRD (ROADMAP 21): on unless config vm_usage is false.
	handlers.StartVMUse(context.Background(), hist)
	handlers.StartUpdateCheck(context.Background())

	r := buildRouter(h, authH, accounts, proxies)

	log.Printf("ProxmoxManager in ascolto su %s", cfg.ListenAddr)
	log.Fatal(http.ListenAndServe(cfg.ListenAddr, r))
}

// newIPMIBox derives from auth.key the key that seals the BMC passwords, distinct from the one of the TOTP secrets.
func newIPMIBox(keyPath string) (*secretbox.Box, error) {
	master, err := secretbox.LoadOrCreateKey(keyPath)
	if err != nil {
		return nil, err
	}
	key, err := secretbox.Derive(master, "pmgr-ipmi-v1")
	if err != nil {
		return nil, err
	}
	return secretbox.New(key)
}

// staticTypes is the allowlist of served extensions: anything else under /static/ is a 404.
// Types are explicit because Go's built-in MIME table has no woff2.
var staticTypes = map[string]string{
	".js":    "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".woff2": "font/woff2",
	".png":   "image/png",
}

func staticHandler() http.Handler {
	sub, err := fs.Sub(staticFiles, "web/static")
	if err != nil {
		log.Fatalf("static: %v", err)
	}
	files := http.StripPrefix("/static/", http.FileServer(http.FS(sub)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ct, ok := staticTypes[strings.ToLower(path.Ext(r.URL.Path))]
		if !ok || strings.HasSuffix(r.URL.Path, "/") { // no directory listings, no unknown types
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		files.ServeHTTP(w, r)
	})
}

// injectRootClasses puts the saved theme and density on <html> so the first paint
// already uses them (no localStorage: the preferences live in config.json). Only
// values accepted by config.ValidTheme / config.ValidDensity are ever written into
// the page; an empty value adds no class (theme: follow the OS, density: comfortable).
func injectRootClasses(page []byte, theme, density string) []byte {
	var classes []string
	if theme != "" && config.ValidTheme(theme) {
		classes = append(classes, theme)
	}
	if density != "" && config.ValidDensity(density) {
		classes = append(classes, density)
	}
	if len(classes) == 0 {
		return page
	}
	return bytes.Replace(page, []byte(`<html lang="it">`), []byte(`<html lang="it" class="`+strings.Join(classes, " ")+`">`), 1)
}

// injectLoginLogo marks the page when a custom login logo is set: the login screen (drawn before any API call)
// reads data-login-logo ("beside" | "replace") and data-login-logo-v (cache busting) from <html>.
func injectLoginLogo(page []byte, l *config.LoginLogo) []byte {
	if l == nil || !config.ValidLogoMode(l.Mode) || l.Version <= 0 {
		return page
	}
	attrs := ` data-login-logo="` + l.Mode + `" data-login-logo-v="` + strconv.FormatInt(l.Version, 10) + `"`
	return bytes.Replace(page, []byte(`<html lang="it"`), []byte(`<html lang="it"`+attrs), 1)
}

func serveIndex(w http.ResponseWriter, r *http.Request) {
	b, err := fs.ReadFile(staticFiles, "web/templates/index.html")
	if err != nil {
		http.Error(w, "not found", 500)
		return
	}
	cfg := config.Get()
	b = injectRootClasses(b, cfg.Theme, cfg.Density)
	b = injectLoginLogo(b, cfg.LoginLogo)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache") // the page varies with the saved theme and density
	w.Write(b)
}

// buildRouter registers every route. Authorization runs as a middleware on all of them (authz.go): each
// route must have a rule in routeAccess, or it is refused.
func buildRouter(h *handlers.Handler, authH *auth.Handlers, accounts *auth.Store, proxies []netip.Prefix) *chi.Mux {
	r := chi.NewRouter()
	r.Use(securityHeaders(proxies))
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(authorize(r, accounts, proxies))
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins: []string{"http://localhost:*", "http://127.0.0.1:*"},
		AllowedMethods: []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders: []string{"*"},
	}))

	// Vendored libraries and fonts (read-only, embedded)
	r.Get("/static/*", staticHandler().ServeHTTP)

	// SPA pages
	for _, path := range []string{"/", "/nodes", "/vms", "/batch", "/cluster", "/provision", "/reports", "/settings", "/console"} {
		r.Get(path, serveIndex)
	}

	// API
	r.Route("/api", func(r chi.Router) {
		r.Use(apiGuard)
		// Accounts (voce 20). Every route below is protected by authorize (routeAccess in authz.go).
		r.Post("/auth/login", authH.Login)
		r.Post("/auth/logout", authH.Logout)
		r.Get("/auth/me", authH.Me)
		r.Get("/auth/logo", h.GetLoginLogo)
		r.Put("/branding/login-logo", h.PutLoginLogo)
		r.Post("/auth/password", authH.ChangePassword)
		r.Get("/auth/setup", authH.SetupStatus)
		r.Post("/auth/setup/totp", authH.SetupTOTP)
		r.Post("/auth/setup/complete", authH.SetupComplete)
		users := usersAPI{store: accounts}
		r.Get("/users", users.list)
		r.Post("/users", users.create)
		r.Put("/users/{name}", users.update)
		r.Post("/users/{name}/reset", users.reset)
		r.Get("/audit", users.audit)
		r.Get("/config", h.GetConfig)
		r.Post("/config", h.SaveConfig)
		r.Post("/config/test", h.TestConnection)

		r.Get("/clusters", h.GetClusters)
		r.Get("/clusters/{idx}/network-settings", h.GetNetworkSettings)
		r.Get("/clusters/{idx}/node-readiness", h.GetNodeReadiness)
		r.Get("/clusters/arch", h.GetClustersArch)
		r.Get("/overview", h.GetOverview)
		r.Get("/clusters/{idx}/tls", h.GetClusterTLS)
		r.Get("/clusters/{idx}/tls/candidate", h.GetClusterTLSCandidate)
		r.Put("/clusters/{idx}/tls", h.PutClusterTLS)
		r.Delete("/clusters/{idx}/tls", h.DeleteClusterTLS)
		r.Get("/clusters/{idx}/node-add", h.GetNodeAdd)
		r.Get("/clusters/{idx}/node-removal", h.GetNodeRemoval)
		r.Get("/clusters/{idx}/ipmi", h.GetIPMISettings)
		r.Put("/clusters/{idx}/ipmi", h.PutIPMISettings)
		r.Get("/clusters/{idx}/sync-access", h.GetSyncAccess)
		r.Post("/clusters/{idx}/sync-access/scan", h.PostSyncScan)
		r.Post("/clusters/{idx}/sync-access/pin", h.PostSyncPin)
		r.Delete("/clusters/{idx}/sync-access/pin/{node}", h.DeleteSyncPin)
		r.Get("/clusters/{idx}/sync-plan", h.GetSyncPlan)
		r.Get("/clusters/{idx}/node-cleanup", h.GetNodeCleanup)
		r.Post("/clusters/{idx}/sync-run", h.PostSyncRun)
		r.Put("/clusters/{idx}/network-settings", h.PutNetworkSettings)
		r.Get("/clusters/{idx}/report-settings", h.GetReportSettings)
		r.Put("/clusters/{idx}/report-settings", h.PutReportSettings)
		r.Post("/clusters/{idx}/report-settings/price-check", h.PriceCheck)
		r.Get("/version", h.Version)
		r.Get("/update-status", h.UpdateStatus)
		r.Post("/update-check", h.UpdateCheck)
		r.Post("/clusters", h.AddCluster)
		r.Put("/clusters/{idx}", h.UpdateCluster)
		r.Delete("/clusters/{idx}", h.DeleteCluster)
		r.Post("/clusters/{idx}/test", h.TestCluster)
		r.Put("/clusters/{idx}/default", h.SetDefaultCluster)

		r.Get("/dashboard", h.GetDashboard)

		r.Get("/nodes", h.GetNodes)
		r.Get("/nodes/{node}/status", h.GetNodeStatus)
		r.Get("/nodes/{node}/rrd", h.GetNodeRRD)
		r.Post("/node-commands", h.PostNodeCommands)
		r.Get("/ipmi", h.GetIPMINodes)
		r.Get("/nodes/{node}/ipmi", h.GetIPMIStatus)
		r.Get("/nodes/{node}/ipmi/impact", h.GetIPMIImpact)
		r.Post("/nodes/{node}/ipmi/on", h.PostIPMIOn)
		r.Post("/ipmi/on", h.PostIPMIOnAll)
		r.Post("/nodes/{node}/ipmi/off", h.PostIPMIOff)
		r.Get("/nodes/{node}/storage", h.GetNodeStorage)

		r.Get("/vms", h.GetAllVMs)
		r.Get("/nodes/{node}/qemu/{vmid}/status", h.GetVMStatus)
		r.Get("/nodes/{node}/qemu/{vmid}/rrd", h.GetVMRRD)
		r.Get("/nodes/{node}/qemu/{vmid}/fsinfo", h.GetVMFSInfo)
		r.Get("/nodes/{node}/qemu/{vmid}/osinfo", h.GetVMOSInfo)
		r.Get("/nodes/{node}/qemu/{vmid}/netinfo", h.GetVMNetInfo)
		r.Post("/nodes/{node}/qemu/{vmid}/dmesg", h.VMDmesg)
		r.Get("/nodes/{node}/qemu/{vmid}/gpu/plan", h.PlanGPU)
		r.Post("/nodes/{node}/qemu/{vmid}/gpu", h.AssignGPU)
		r.Delete("/nodes/{node}/qemu/{vmid}/gpu/{slot}", h.UnassignGPU)
		r.Post("/nodes/{node}/qemu/{vmid}/action/{action}", h.VMAction)
		r.Post("/nodes/{node}/qemu/{vmid}/snapshot", h.VMSnapshot)
		r.Post("/nodes/{node}/qemu/{vmid}/migrate", h.VMMigrate)
		r.Post("/nodes/{node}/qemu/{vmid}/adduser", h.AddVMUser)
		r.Post("/nodes/{node}/qemu/{vmid}/adddisk", h.AddVMDisk)
		r.Post("/nodes/{node}/qemu/{vmid}/setup-disk", h.SetupVMDisk)
		r.Post("/nodes/{node}/qemu/{vmid}/termproxy", h.TermproxyCreate)
		r.Get("/nodes/{node}/qemu/{vmid}/termproxy-ws", h.TermproxyWS)
		r.Delete("/nodes/{node}/qemu/{vmid}", h.DeleteVM)

		r.Post("/batch", h.BatchAction)

		r.Post("/nodes/{node}/lxc/{vmid}/action/{action}", h.ContainerAction)
		r.Post("/nodes/{node}/lxc/{vmid}/snapshot", h.ContainerSnapshot)
		r.Delete("/nodes/{node}/lxc/{vmid}", h.DeleteContainer)

		// Provisioning
		r.Get("/templates", h.GetTemplates)
		r.Get("/nextid", h.GetNextVMID)
		r.Get("/groups", h.GetGroups)
		r.Put("/nodes/{node}/{kind}/{vmid}/groups", h.SetGroups)

		r.Get("/storage", h.GetStorage)
		r.Get("/pools", h.GetPools)
		r.Get("/tasks", h.GetClusterTasks)

		r.Get("/metrics", h.GetMetrics)
		r.Get("/top", h.GetTopVMs)
		r.Get("/ceph/summary", h.GetCephSummary())
		r.Get("/gpus", h.GetGPUs())
		r.Get("/gpu-usage", h.GetGPUUsage)
		r.Get("/reports/{model}", h.GetReport)
		r.Get("/provision/advice", h.GetProvisionAdvice)
		r.Put("/gpu-models", h.PutGPUModel)
		r.Get("/package-catalog", h.GetPackageCatalog)
		r.Get("/soft-templates", h.GetSoftTemplates)
		r.Post("/soft-templates", h.PostSoftTemplate)
		r.Put("/soft-templates/{id}", h.PutSoftTemplate)
		r.Delete("/soft-templates/{id}", h.DeleteSoftTemplate)
		r.Post("/provision/job", h.PostProvisionJob)
		r.Get("/provision/job", h.GetProvisionJob)
		r.Get("/balance", h.GetBalance)
		r.Post("/balance/step", h.PostBalanceStep)
		r.Get("/balance/task", h.GetBalanceTask)
		r.Get("/balance/job", h.GetBalanceJob)
		r.Post("/balance/job/decide", h.PostBalanceJobDecide)
		r.Get("/ceph", h.GetCeph())
	})
	return r
}
