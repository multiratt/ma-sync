package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ma-rocknix/internal/audio"
	"ma-rocknix/internal/config"
	"ma-rocknix/internal/logging"
	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/offline"
	"ma-rocknix/internal/store"
	"ma-rocknix/internal/ui"
	"ma-rocknix/internal/version"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "-h", "--help", "help":
			printUsage()
			return
		case "-v", "--version", "version":
			fmt.Println("ma-rocknix", version.AppVersion)
			return
		case "gui":
			runGUI()
			return
		case "login":
			runLogin(os.Args[2:])
			return
		case "status":
			runStatus()
			return
		case "sync":
			runSync()
			return
		case "search":
			runSearch(os.Args[2:])
			return
		case "scan":
			runScan()
			return
		default:
			fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", os.Args[1])
			printUsage()
			os.Exit(1)
		}
	}
	runGUI()
}

func printUsage() {
	fmt.Print(`MA-Sync for ROCKNIX OS (Music Assistant Cloud & Offline Handheld)

Usage:
  ma-rocknix [command] [flags]

Commands:
  gui                                Launch SDL2 handheld interface (default)
  login --server <url> [--token T]   Authenticate with Music Assistant
  status                             Show config, online state, and cache stats
  sync                               Sync catalog & flush offline pending ops
  search --q <query>                 Search cached + online tracks
  scan                               Scan local SD card music directory
  version                            Print version
`)
}

func openEnv() (*config.Config, *store.Store, *ma.Client, *offline.Manager) {
	cfg, err := config.Load("")
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	logging.SetVerbose(cfg.LogLevel == "verbose")
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	cli := ma.NewClient(cfg.ServerURL, cfg.Token, cfg.InsecureSkipVerify)
	off := offline.NewManager(cfg, st, cli)
	return cfg, st, cli, off
}

func runGUI() {
	cfg, err := config.Load("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}
	_ = os.MkdirAll(cfg.LogsDir(), 0o755)
	lw, lerr := logging.NewRotatingFileWriter(filepath.Join(cfg.LogsDir(), "app.log"), int64(cfg.LogMaxSizeKB)*1024)
	if lerr == nil {
		log.SetOutput(lw)
		defer lw.Close()
	}
	logging.SetVerbose(cfg.LogLevel == "verbose")
	log.Printf("=== MA-Sync %s starting (appDir=%s server=%s device=%q clientID=%s logLevel=%s logMaxKB=%d) ===",
		version.AppVersion, cfg.AppDir(), cfg.ServerURL, cfg.DeviceName, cfg.ClientID, cfg.LogLevel, cfg.LogMaxSizeKB)

	st, err := store.Open(cfg.DBPath())
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer st.Close()

	cli := ma.NewClient(cfg.ServerURL, cfg.Token, cfg.InsecureSkipVerify)
	off := offline.NewManager(cfg, st, cli)
	if cleaned := off.CleanPartFiles(); cleaned > 0 {
		logging.Info("AUDIO", "cleaned %d stale .part cache file(s) on startup", cleaned)
	}
	eng := audio.NewEngine(cfg, st, cli, off.IsOnline)
	defer eng.Close()

	app, err := ui.NewApp(cfg, st, cli, off, eng)
	if err != nil {
		log.Fatalf("init ui: %v", err)
	}
	if lw != nil {
		app.SetLogWriter(lw)
	}
	if err := app.Run(); err != nil {
		log.Fatalf("ui error: %v", err)
	}
}

func runLogin(args []string) {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	server := fs.String("server", "", "Music Assistant server URL")
	user := fs.String("user", "", "Username")
	pass := fs.String("pass", "", "Password")
	token := fs.String("token", "", "Long-lived access token")
	skipTLS := fs.Bool("skip-tls", false, "Skip TLS verification")
	_ = fs.Parse(args)

	cfg, st, _, _ := openEnv()
	defer st.Close()

	u := strings.TrimRight(strings.TrimSpace(*server), "/")
	if u == "" {
		u = cfg.ServerURL
	}
	if u == "" {
		log.Fatal("--server is required")
	}
	cli := ma.NewClient(u, "", *skipTLS)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if *token != "" {
		cli.SetToken(*token)
		me, err := cli.GetMe(ctx)
		if err != nil {
			log.Fatalf("verify token: %v", err)
		}
		cfg.Token = *token
		cfg.Username = me.Username
		cfg.UserDisplayName = me.DisplayName
	} else {
		if *user == "" || *pass == "" {
			log.Fatal("provide --token or both --user and --pass")
		}
		tok, me, err := cli.Login(ctx, *user, *pass, cfg.DeviceName)
		if err != nil {
			log.Fatalf("login failed: %v", err)
		}
		cfg.Token = tok
		cfg.Username = *user
		if me != nil {
			cfg.UserDisplayName = me.DisplayName
		}
	}
	cfg.ServerURL = u
	cfg.InsecureSkipVerify = *skipTLS
	if err := cfg.Save(); err != nil {
		log.Fatalf("save config: %v", err)
	}
	fmt.Printf("Logged in as %s -> %s\n", cfg.Username, cfg.ConfigPath())
}

func runStatus() {
	cfg, st, _, off := openEnv()
	defer st.Close()
	online, _ := off.CheckOnline(context.Background())
	stats, _ := st.GetCacheStats()
	fmt.Printf("App Dir:        %s\n", cfg.AppDir())
	fmt.Printf("Server URL:     %s (configured=%v)\n", cfg.ServerURL, cfg.IsConfigured())
	fmt.Printf("Client ID:      %s\n", cfg.ClientID)
	fmt.Printf("Online:         %v (MA v%s)\n", online, off.ServerVersion())
	fmt.Printf("Quality:        %s  (AutoCache=%v, MaxCache=%d MB)\n", cfg.StreamQuality, cfg.AutoCacheOnPlay, cfg.MaxCacheMB)
	fmt.Printf("Cached Tracks:  %d (%d bytes, %d pinned)\n", stats.CacheTrackCount, stats.CacheBytes, stats.PinnedCount)
	fmt.Printf("SD Local:       %d (%d bytes)\n", stats.SDLocalCount, stats.SDLocalBytes)
	fmt.Printf("Pin Queue:      %d  |  Pending Ops: %d\n", stats.PinQueuedCount, stats.PendingOpsCount)
}

func runSync() {
	_, st, _, off := openEnv()
	defer st.Close()
	ctx := context.Background()
	online, _ := off.CheckOnline(ctx)
	if !online {
		fmt.Println("Offline — skipping sync")
		return
	}
	f, _ := off.FlushPendingOps(ctx)
	fmt.Printf("Flushed %d pending offline op(s)\n", f)
	if err := off.SyncCatalog(ctx, func(msg string) { fmt.Println(msg) }); err != nil {
		log.Fatalf("sync failed: %v", err)
	}
}

func runSearch(args []string) {
	fs := flag.NewFlagSet("search", flag.ExitOnError)
	q := fs.String("q", "", "Search query")
	_ = fs.Parse(args)
	_, st, cli, off := openEnv()
	defer st.Close()
	tracks, _ := st.ListTracks(*q, false, false, "", 30, 0)
	for _, t := range tracks {
		fmt.Printf("[LOCAL] %s — %s (%s)\n", t.Name, t.Artist, t.URI)
	}
	if online, _ := off.CheckOnline(context.Background()); online && *q != "" {
		res, err := cli.Search(context.Background(), *q, 20)
		if err == nil {
			for _, t := range res.Tracks {
				fmt.Printf("[CLOUD] %s — %s (%s)\n", t.DisplayName(), t.ArtistNames(), t.URI)
			}
		}
	}
}

func runScan() {
	cfg, st, _, off := openEnv()
	defer st.Close()
	n, err := off.ScanSDMusic()
	if err != nil {
		log.Fatalf("scan %s: %v", cfg.MusicDir, err)
	}
	fmt.Printf("Scanned %d track(s) in %s\n", n, cfg.MusicDir)
}
