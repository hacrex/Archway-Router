// Command archway is a local OpenAI-compatible LLM gateway (phases 1 and 2).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/example/archway/internal/admin"
	"github.com/example/archway/internal/api"
	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/budget"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/localruntime"
	"github.com/example/archway/internal/managed"
	"github.com/example/archway/internal/router"
	"github.com/example/archway/internal/store"
)

const usage = `archway <command> [flags]

  intelligence              unified task-aware routing (intelligence help)
  agent                     bounded interactive agent loop (agent help)
  mcp                       operator-approved local MCP tools (mcp help)
  knowledge                 local encrypted document workspace (knowledge help)
  runtime                   manage an existing local Ollama runtime (runtime help)
  setup                     create your config, secrets and state folder (safe to re-run)
  serve                     start the gateway
  service install|uninstall|status
                            start Archway at login (systemd, launchd or Task Scheduler)
  doctor [-live]            check your setup and say how to fix each problem
  update                    replace this binary with the latest release (checksum verified)
  launch CLIENT             run claude, aider, codex, hermes or opencode through the router
  version                   print the version
  check                     validate the config and show provider key counts
  keygen                    print a new ARCHWAY_MASTER_KEY (encrypts provider keys stored by the UI)
  ping [-combo NAME]        send one tiny request to every target and report what works
  ledger pending            list unresolved strict budget reservations (gateway stopped)
  ledger reconcile -id ID -actual-usd AMOUNT
                            settle using verified billing (gateway stopped)
  stats [-since 24h]        requests, errors, tokens, cost per target, and quota use today
  keys create -name NAME    create a client key (printed once) [-combos a,b] [-providers p,q] [-network-policy local_only|cloud_only|hybrid]
  keys list                 list client keys
  keys revoke ID            revoke a client key

All commands accept -config PATH. Without it, ./config.json is used if present,
otherwise the file made by "archway setup". Secrets in archway.env next to the
config are loaded automatically; real environment variables win.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "intelligence":
		err = intelligenceCmd(os.Args[2:])
	case "agent":
		err = agentCmd(os.Args[2:])
	case "mcp":
		err = mcpCmd(os.Args[2:])
	case "knowledge":
		err = knowledgeCmd(os.Args[2:])
	case "runtime":
		err = runtimeCmd(os.Args[2:])
	case "setup":
		err = setupCmd(os.Args[2:])
	case "doctor":
		err = doctorCmd(os.Args[2:])
	case "update":
		err = updateCmd(os.Args[2:])
	case "launch":
		err = launchCmd(os.Args[2:])
	case "service":
		err = serviceCmd(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Println("archway", version, runtime.GOOS+"/"+runtime.GOARCH)
	case "serve":
		err = serve(os.Args[2:])
	case "check":
		err = check(os.Args[2:])
	case "keygen":
		fmt.Println("ARCHWAY_MASTER_KEY=" + managed.NewMasterKey())
		fmt.Fprintln(os.Stderr, "Keep this value safe and out of config files. Losing it makes stored provider keys unreadable.")
	case "ping":
		err = ping(os.Args[2:])
	case "ledger":
		err = budgetLedger(os.Args[2:])
	case "stats":
		err = stats(os.Args[2:])
	case "keys":
		err = keys(os.Args[2:])
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		var code exitCode
		if errors.As(err, &code) {
			os.Exit(int(code))
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func loadCfg(fs *flag.FlagSet, args []string) (*config.Config, error) {
	path := fs.String("config", "", "config file (default: ./config.json, then the folder made by archway setup)")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	p := resolveConfigPath(*path)
	if err := loadEnvFile(filepath.Join(filepath.Dir(p), "archway.env")); err != nil {
		return nil, err
	}
	return config.Load(p)
}

// loadAll loads config.json plus the UI-managed providers and combos.
func loadAll(base *config.Config) (*managed.Manager, error) {
	master, err := managed.ParseMasterKey(os.Getenv("ARCHWAY_MASTER_KEY"))
	if err != nil {
		return nil, err
	}
	return managed.Open(base.DataDir, base, master)
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	runtimeKind := fs.String("runtime-kind", "", "opt-in runtime kind: ollama, llamacpp, lmstudio")
	runtimeEndpoint := fs.String("runtime-endpoint", "", "opt-in local runtime endpoint")
	ollamaEndpoint := fs.String("ollama-endpoint", "", "opt-in local Ollama management endpoint")
	requiredListen := fs.String("require-listen", "", "reject config unless its listen address exactly matches (desktop lifecycle)")
	parentStdin := fs.Bool("parent-stdin", false, "stop when owning desktop process closes stdin")
	base, err := loadCfg(fs, args)
	if err != nil {
		return err
	}
	if *requiredListen != "" && base.Listen != *requiredListen {
		return errors.New("gateway listen address differs from desktop endpoint")
	}
	mgr, err := loadAll(base)
	if err != nil {
		return err
	}
	cfg := mgr.Effective()
	endpoint := *ollamaEndpoint
	if endpoint == "" {
		endpoint = os.Getenv("ARCHWAY_OLLAMA_ENDPOINT")
	}
	kind := *runtimeKind
	if kind == "" {
		kind = os.Getenv("ARCHWAY_RUNTIME_KIND")
	}
	generic := *runtimeEndpoint
	if generic == "" {
		generic = os.Getenv("ARCHWAY_RUNTIME_ENDPOINT")
	}
	if endpoint != "" && (generic != "" || (kind != "" && kind != localruntime.Ollama)) {
		return errors.New("conflicting legacy Ollama and runtime settings")
	}
	if generic != "" {
		endpoint = generic
	}
	if kind != "" && endpoint == "" {
		return errors.New("runtime kind requires an explicit runtime endpoint")
	}
	if kind == "" {
		kind = localruntime.Ollama
	}
	var runtimeService *localruntime.Service
	if endpoint != "" {
		host, _, _ := net.SplitHostPort(cfg.Listen)
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return errors.New("runtime management requires a numeric loopback gateway listener")
		}
		if len(os.Getenv("ARCHWAY_ADMIN_TOKEN")) < 16 {
			return errors.New("runtime management requires an admin token")
		}
		if cfg.NetworkPolicy == "cloud_only" {
			return errors.New("runtime management unavailable in cloud-only mode")
		}
		client, err := localruntime.Open(kind, endpoint, os.Getenv("ARCHWAY_RUNTIME_API_TOKEN"))
		if err != nil {
			return err
		}
		runtimeService = localruntime.NewService(client, (cfg.NetworkPolicy == "" || cfg.NetworkPolicy == "legacy" || cfg.NetworkPolicy == "hybrid") && os.Getenv("ARCHWAY_RUNTIME_ALLOW_PULL") == "1")
		defer runtimeService.Close()
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if !mgr.KeyStorage() {
		log.Info("UI key storage off: set ARCHWAY_MASTER_KEY (run: archway keygen) to add provider keys from the admin UI")
	}

	ks, err := auth.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	if list, _ := ks.List(); len(list) == 0 {
		log.Warn("no client keys yet: every request will be rejected. Run: archway keys create -name hermes")
	}
	lock, err := budget.LockDirectory(cfg.DataDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	st, err := store.OpenJSONL(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	var bs *store.BodyStore
	if cfg.BodyLogs.Enabled {
		bs, err = store.OpenBodyLog(cfg.DataDir)
		if err != nil {
			return err
		}
		defer bs.Close()
	}

	for _, p := range cfg.Providers {
		if len(p.KeyEnvs) > 0 && len(p.Keys()) == 0 {
			log.Warn("provider has no keys: none of its key_envs are set", "provider", p.Name, "key_envs", p.KeyEnvs)
		}
	}
	if !cfg.IsLoopback() {
		log.Warn("listening on a non-loopback address; put TLS in front of this", "listen", cfg.Listen)
	}

	rt := router.New(cfg, router.Options{})
	mgr.Attach(rt)
	seedQuota(rt, st, log)
	guard := &budget.Guard{Store: st, Daily: cfg.Budget.DailyUSD, Monthly: cfg.Budget.MonthlyUSD,
		KeyCaps: cfg.Budget.Keys, ComboCaps: cfg.Budget.Combos, WarningPct: cfg.Budget.WarningPct}
	if cfg.StrictBudget {
		records, err := st.StrictRecent()
		if err != nil {
			return err
		}
		ledger, err := budget.OpenLedger(cfg.DataDir, records)
		if err != nil {
			return err
		}
		defer ledger.Close()
		guard.Ledger = ledger
		log.Info("strict budget ledger enabled")
	}
	mgr.AttachBudget(guard)
	if guard.Enabled() {
		log.Info("budget caps on", "daily_usd", guard.Daily, "monthly_usd", guard.Monthly,
			"key_caps", len(guard.KeyCaps), "combo_caps", len(guard.ComboCaps))
	}
	srv := &api.Server{
		Router:             rt,
		Keys:               ks,
		Store:              st,
		Log:                log,
		StreamUsage:        !cfg.DisableStreamUsage,
		Budget:             guard,
		Bodies:             bs,
		BodyLogsRedactKeys: cfg.BodyLogs.RedactKeys,
		BodyLogsMaxBytes:   cfg.BodyLogs.MaxBytes,
	}
	root := http.NewServeMux()
	root.Handle("/", srv.Handler())
	if tok := os.Getenv("ARCHWAY_ADMIN_TOKEN"); tok == "" {
		log.Info("admin UI disabled: set ARCHWAY_ADMIN_TOKEN (16+ characters) to enable it")
	} else if len(tok) < 16 {
		return errors.New("ARCHWAY_ADMIN_TOKEN must be at least 16 characters")
	} else {
		ad := &admin.Server{Token: tok, Router: rt, Keys: ks, Store: st, Listen: cfg.Listen, Manager: mgr, Budget: guard, Bodies: bs, Runtime: runtimeService}
		root.Handle("/admin/", ad.Handler())
		log.Info("admin UI enabled", "url", "http://"+cfg.Listen+"/admin/")
	}
	hs := &http.Server{
		Addr:              cfg.Listen,
		Handler:           root,
		ReadHeaderTimeout: 10 * time.Second,
		// No WriteTimeout: SSE streams can run for minutes.
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *parentStdin {
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); stop() }()
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		hs.Shutdown(sctx)
	}()

	// Body-log retention: prune bodies older than MaxDays once an hour.
	if bs != nil && cfg.BodyLogs.MaxDays > 0 {
		go func() {
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if err := bs.Retain(cfg.BodyLogs.MaxDays); err != nil {
						log.Warn("body-log retention failed", "err", err)
					}
				}
			}
		}()
	}

	log.Info("archway listening", "addr", cfg.Listen, "providers", len(cfg.Providers), "combos", len(cfg.Combos))
	if *parentStdin {
		listener, err := net.Listen("tcp", cfg.Listen)
		if err != nil {
			return err
		}
		defer listener.Close()
		// The desktop parent waits for this only after the bind succeeds.
		fmt.Printf("Archway gateway ready: %s\n", cfg.Listen)
		if err = hs.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	} else if err := hs.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func check(args []string) error {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	base, err := loadCfg(fs, args)
	if err != nil {
		return err
	}
	mgr, err := loadAll(base)
	if err != nil {
		return err
	}
	cfg := mgr.Effective()
	fmt.Printf("config ok. listen=%s loopback=%v\n", cfg.Listen, cfg.IsLoopback())
	for _, p := range cfg.Providers {
		fmt.Printf("  provider %-12s keys=%d rpm=%d max_concurrent=%d\n", p.Name, len(p.Keys()), p.RPM, p.MaxConcurrent)
	}
	for _, c := range cfg.Combos {
		var ts []string
		for _, t := range c.Targets {
			ts = append(ts, t.String())
		}
		fmt.Printf("  combo    %-12s %s: %s\n", c.Name, c.Strategy, strings.Join(ts, " -> "))
	}
	return nil
}

func keys(args []string) error {
	if len(args) == 0 {
		return errors.New("keys: want create, list or revoke")
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("keys "+sub, flag.ExitOnError)
	name := fs.String("name", "", "key name (create)")
	combos := fs.String("combos", "", "comma-separated allowed combos (create); empty = all")
	providers := fs.String("providers", "", "comma-separated allowed providers (create); empty = all")
	mode := fs.String("network-policy", "", "client network policy (create)")
	cfg, err := loadCfg(fs, rest)
	if err != nil {
		return err
	}
	ks, err := auth.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	switch sub {
	case "create":
		if *name == "" {
			return errors.New("keys create: -name is required")
		}
		var allowed []string
		if *combos != "" {
			allowed = strings.Split(*combos, ",")
		}
		var allowedP []string
		if *providers != "" {
			allowedP = strings.Split(*providers, ",")
		}
		token, k, err := ks.CreateScoped(*name, allowed, allowedP, *mode)
		if err != nil {
			return err
		}
		fmt.Printf("id:  %s\nkey: %s\n(shown once; only a hash is stored)\n", k.ID, token)
	case "list":
		list, err := ks.List()
		if err != nil {
			return err
		}
		for _, k := range list {
			fmt.Printf("%s  %-16s revoked=%v combos=%v providers=%v network_policy=%s created=%s\n", k.ID, k.Name, k.Revoked, k.AllowedCombos, k.AllowedProviders, k.NetworkPolicy, k.Created.Format(time.RFC3339))
		}
	case "revoke":
		if fs.NArg() != 1 {
			return errors.New("keys revoke: want one key ID")
		}
		return ks.Revoke(fs.Arg(0))
	default:
		return fmt.Errorf("keys: unknown subcommand %q", sub)
	}
	return nil
}

// seedQuota rebuilds today's per-provider usage from the request log so daily
// quotas survive a restart.
func seedQuota(rt *router.Router, st store.Store, log *slog.Logger) {
	now := time.Now().UTC()
	recs, err := st.Since(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC))
	if err != nil {
		log.Warn("could not seed quota from log", "err", err)
		return
	}
	req, tok := map[string]int{}, map[string]int64{}
	for _, r := range recs {
		if i := strings.Index(r.Target, "/"); i > 0 && r.Status/100 == 2 {
			req[r.Target[:i]]++
			tok[r.Target[:i]] += r.TokensIn + r.TokensOut
			if r.Err == "" && (!r.Stream || r.StreamOutcome == "" || r.StreamOutcome == "complete") {
				rt.SeedOK(r.Target[:i], r.TS)
			}
		}
	}
	for p := range req {
		rt.Seed(p, req[p], tok[p])
	}
}

func stats(args []string) error {
	fs := flag.NewFlagSet("stats", flag.ExitOnError)
	since := fs.Duration("since", 24*time.Hour, "look back this far")
	base, err := loadCfg(fs, args)
	if err != nil {
		return err
	}
	mgr, err := loadAll(base)
	if err != nil {
		return err
	}
	cfg := mgr.Effective()
	st, err := store.OpenJSONL(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	recs, err := st.Since(time.Now().Add(-*since))
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "TARGET\tREQS\tPROVIDER ERRS\tCLIENT ERRS\tTOK IN\tTOK OUT\tCOST USD\tAVG MS\n")
	var total store.Row
	for _, r := range store.Summarize(recs) {
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%.4f\t%d\n", r.Target, r.Requests, r.Errors, r.ClientErrors, r.TokensIn, r.TokensOut, r.CostUSD, r.AvgLatency)
		total.Requests += r.Requests
		total.Errors += r.Errors
		total.ClientErrors += r.ClientErrors
		total.TokensIn += r.TokensIn
		total.TokensOut += r.TokensOut
		total.CostUSD += r.CostUSD
	}
	fmt.Fprintf(tw, "TOTAL\t%d\t%d\t%d\t%d\t%d\t%.4f\t\n", total.Requests, total.Errors, total.ClientErrors, total.TokensIn, total.TokensOut, total.CostUSD)
	tw.Flush()

	now := time.Now().UTC()
	today, _ := st.Since(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC))
	req, tok := map[string]int{}, map[string]int64{}
	for _, r := range today {
		if i := strings.Index(r.Target, "/"); i > 0 && r.Status/100 == 2 {
			req[r.Target[:i]]++
			tok[r.Target[:i]] += r.TokensIn + r.TokensOut
		}
	}
	fmt.Println("\nQuota today (UTC):")
	for _, p := range cfg.Providers {
		fmt.Printf("  %-12s requests %d%s  tokens %d%s\n", p.Name, req[p.Name], limit(int64(p.DailyRequests)), tok[p.Name], limit(p.DailyTokens))
	}
	return nil
}

func limit(n int64) string {
	if n == 0 {
		return " (no limit)"
	}
	return fmt.Sprintf(" / %d", n)
}

// ping checks each target on its own (not through fallback) with one tiny
// request, so a bad key or model name shows up before a client hits it.
// It makes real calls with your real keys and may use a little free-tier quota.
func ping(args []string) error {
	fs := flag.NewFlagSet("ping", flag.ExitOnError)
	only := fs.String("combo", "", "only targets of this combo")
	base, err := loadCfg(fs, args)
	if err != nil {
		return err
	}
	mgr, err := loadAll(base)
	if err != nil {
		return err
	}
	cfg := mgr.Effective()
	if cfg.StrictBudget {
		return errors.New("ping is disabled in strict budget mode; use an authenticated /v1 request instead")
	}
	rt := router.New(cfg, router.Options{})
	seen := map[string]bool{}
	fails := 0
	body := []byte(`{"model":"x","max_tokens":8,"messages":[{"role":"user","content":"Reply with the single word OK."}]}`)
	for _, c := range cfg.Combos {
		if *only != "" && c.Name != *only {
			continue
		}
		for _, t := range c.Targets {
			if seen[t.String()] {
				continue
			}
			seen[t.String()] = true
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			start := time.Now()
			out, err := rt.Dispatch(ctx, t.String(), body)
			cancel()
			ms := time.Since(start).Milliseconds()
			switch {
			case err != nil:
				fails++
				fmt.Printf("FAIL  %-40s %dms  %v\n", t, ms, err)
			case out.Resp.StatusCode/100 != 2:
				fails++
				b, _ := io.ReadAll(io.LimitReader(out.Resp.Body, 300))
				out.Resp.Body.Close()
				fmt.Printf("FAIL  %-40s %dms  HTTP %d %s\n", t, ms, out.Resp.StatusCode, strings.TrimSpace(string(b)))
			default:
				out.Resp.Body.Close()
				fmt.Printf("ok    %-40s %dms\n", t, ms)
			}
		}
	}
	if fails > 0 {
		return fmt.Errorf("%d target(s) failed", fails)
	}
	return nil
}
