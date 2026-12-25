// Command site serves the personal site: public static pages, admin session
// endpoints and (in later milestones) the certificate/portfolio/KB APIs.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/big"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Lether1994/p-site/internal/auth"
	"github.com/Lether1994/p-site/internal/server"
	"github.com/Lether1994/p-site/web"
)

const initialPasswordAlphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// generateInitialPassword returns a 16-character random password (crypto/rand,
// no ambiguous 0/O/1/l/I characters) used for first-run deployments that have
// no ADMIN_PASSWORD / ADMIN_PASSWORD_HASH configured.
func generateInitialPassword() (string, error) {
	out := make([]byte, 16)
	max := big.NewInt(int64(len(initialPasswordAlphabet)))
	for i := range out {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = initialPasswordAlphabet[n.Int64()]
	}
	return string(out), nil
}

// envBool parses a boolean environment variable ("1", "true", "yes", "on").
func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "hash-password" {
		hashPasswordCmd(os.Args[2:])
		return
	}

	addr := env("SITE_ADDR", ":8080")
	dataDir := env("SITE_DATA", "./data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		log.Fatalf("create data dir: %v", err)
	}

	cfgPath := env("SITE_CONFIG", filepath.Join(dataDir, "site.config.json"))
	siteCfg, err := server.LoadSiteConfig(cfgPath)
	if err != nil {
		log.Fatalf("site config %s: %v", cfgPath, err)
	}
	if siteCfg.Owner != "" {
		log.Printf("site identity: %s (%s)", siteCfg.Title, siteCfg.Owner)
	}

	var contentFS fs.FS
	contentDir := env("SITE_CONTENT_DIR", filepath.Join(dataDir, "content"))
	if st, statErr := os.Stat(contentDir); statErr == nil && st.IsDir() {
		contentFS = os.DirFS(contentDir)
		log.Printf("content override dir: %s", contentDir)
	}

	var webFS fs.FS
	if dir := env("SITE_WEB_DIR", ""); dir != "" {
		webFS = os.DirFS(dir)
		log.Printf("web assets: disk %q (hot reload)", dir)
	} else {
		webFS = web.FS
		log.Print("web assets: embedded")
	}

	adminHashPath := filepath.Join(dataDir, "admin.json")
	adminHash, fromAdminFile, err := server.LoadAdminHash(adminHashPath)
	if err != nil {
		log.Fatalf("admin password file %s: %v", adminHashPath, err)
	}
	generatedInitialPassword := false
	switch {
	case fromAdminFile:
		log.Printf("admin password: from %s", adminHashPath)
	case env("ADMIN_PASSWORD_HASH", "") != "":
		adminHash = env("ADMIN_PASSWORD_HASH", "")
		log.Print("admin password: from ADMIN_PASSWORD_HASH")
	case os.Getenv("ADMIN_PASSWORD") != "":
		h, herr := auth.HashPassword(os.Getenv("ADMIN_PASSWORD"))
		if herr != nil {
			log.Fatalf("hash ADMIN_PASSWORD: %v", herr)
		}
		adminHash = h
		log.Print("admin password: from ADMIN_PASSWORD (hashed at startup); change it in the admin console or use ADMIN_PASSWORD_HASH")
	default:
		// No configured initial password: generate a random one for this run and
		// print it once to the startup log. First login still forces changing it.
		pw, perr := generateInitialPassword()
		if perr != nil {
			log.Fatalf("generate initial admin password: %v", perr)
		}
		h, herr := auth.HashPassword(pw)
		if herr != nil {
			log.Fatalf("hash generated admin password: %v", herr)
		}
		adminHash = h
		generatedInitialPassword = true
		log.Printf("admin password: no ADMIN_PASSWORD/ADMIN_PASSWORD_HASH set; generated initial password: %s (printed on every startup until you change it in the admin panel; no forced change required)", pw)
	}

	secret, err := sessionSecret(dataDir, env("SESSION_SECRET", ""))
	if err != nil {
		log.Fatalf("session secret: %v", err)
	}

	if envBool("SITE_TRUST_PROXY") {
		log.Print("trusting proxy headers (SITE_TRUST_PROXY=true): CF-Connecting-IP / X-Forwarded-For")
	}
	srv, err := server.New(server.Config{
		DataDir:                  dataDir,
		WebFS:                    webFS,
		ContentFS:                contentFS,
		SiteCfg:                  siteCfg,
		AdminHash:                adminHash,
		AdminHashPath:            adminHashPath,
		ConfigPath:               cfgPath,
		SessionSecret:            secret,
		TrustProxyHeaders:        envBool("SITE_TRUST_PROXY"),
		GeneratedInitialPassword: generatedInitialPassword,
		SeedSamples:              true,
	})
	if err != nil {
		log.Fatalf("server: %v", err)
	}

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		log.Printf("site listening on %s", addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
	log.Print("shutdown complete")
}

// sessionSecret returns the HMAC key for admin sessions. It prefers
// SESSION_SECRET; otherwise a random key is created once and kept in
// <dataDir>/session.key so sessions survive restarts.
func sessionSecret(dataDir, fromEnv string) ([]byte, error) {
	if fromEnv != "" {
		if len(fromEnv) < 32 {
			return nil, errors.New("SESSION_SECRET must be at least 32 characters")
		}
		return []byte(fromEnv), nil
	}
	keyPath := filepath.Join(dataDir, "session.key")
	if b, err := os.ReadFile(keyPath); err == nil {
		key, decErr := hex.DecodeString(strings.TrimSpace(string(b)))
		if decErr == nil && len(key) >= 32 {
			return key, nil
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)), 0o600); err != nil {
		return nil, err
	}
	log.Printf("generated session key at %s", keyPath)
	return key, nil
}

// hashPasswordCmd prints ADMIN_PASSWORD_HASH for a password read from argv or
// stdin. Usage: site hash-password [password]
func hashPasswordCmd(args []string) {
	var pw string
	if len(args) > 0 {
		pw = args[0]
	} else {
		fmt.Fprint(os.Stderr, "password: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			log.Fatalf("read password: %v", err)
		}
		pw = strings.TrimRight(line, "\r\n")
	}
	h, err := auth.HashPassword(pw)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(h)
}
