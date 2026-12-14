// Copyright 2025 The 115driver Authors. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/SheltonZhu/115driver/mcp/server"
	"github.com/SheltonZhu/115driver/pkg/driver"
	"github.com/spf13/viper"
)

var (
	cookie    = flag.String("cookie", "", "115 driver cookie for authentication")
	profile   = flag.String("profile", "", "Config profile name (default 'main')")
	configDir = flag.String("config", "", "Config file path (default ~/.115driver/config.toml)")

	localRoot = flag.String("local-root", "", "allow MCP local file tools to read/write only under this directory")
	cloudRoot = flag.String(
		"cloud-root",
		"",
		"restrict MCP cloud tools to this 115 directory (directory ID or absolute path, e.g. /backup); empty disables the restriction",
	)
	urlUploadMaxBytes = flag.Int64(
		"url-upload-max-bytes",
		2<<30,
		"maximum bytes for upload_from_url downloads, use 0 to disable",
	)
	downloadMaxBytes = flag.Int64(
		"download-max-bytes",
		0,
		"maximum bytes for download_file downloads, use 0 to disable",
	)
	allowDestructive = flag.Bool(
		"allow-destructive-tools",
		false,
		"register MCP tools that mutate 115 cloud state",
	)
	downloadTimeout = flag.Duration(
		"download-timeout",
		2*time.Hour,
		"timeout for MCP HTTP downloads and URL uploads, use 0 to disable",
	)
	help = flag.Bool("help", false, "display help information")
)

func main() {
	flag.Parse()

	if *help {
		fmt.Fprintf(os.Stderr, "Usage: %s [OPTIONS]\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "115 Driver MCP Server - Provides access to 115 cloud storage via MCP protocol\n\n")
		fmt.Fprintf(os.Stderr, "Options:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nExamples:\n")
		fmt.Fprintf(os.Stderr, "  With explicit cookie:   %s --cookie=\"UID=xxx;CID=xxx;SEID=xxx\"\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  From config file:       %s --profile main\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "\nThe --cookie flag can be omitted if the config file (~/.115driver/config.toml)\n")
		fmt.Fprintf(os.Stderr, "has a valid cookie under the specified profile. Run '115driver login' first.\n")
		fmt.Fprintf(os.Stderr, "\nRestrict cloud tools to one directory subtree:\n")
		fmt.Fprintf(os.Stderr, "  %s --profile main --cloud-root /backup --allow-destructive-tools\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  (--cloud-root accepts a directory ID or an absolute path)\n")
		os.Exit(1)
	}

	if err := validateOptions(*urlUploadMaxBytes, *downloadMaxBytes, *downloadTimeout); err != nil {
		log.Fatalf("Invalid options: %v", err)
	}

	// Resolve cookie: --cookie flag > config file
	cookieStr := *cookie
	if cookieStr == "" {
		cookieStr = readConfigValue(*configDir, *profile, "cookie")
	}

	if cookieStr == "" {
		fmt.Fprintf(os.Stderr, "Error: Cookie is required. Provide via --cookie or configure in ~/.115driver/config.toml (run '115driver login' first).\n")
		fmt.Fprintf(os.Stderr, "Usage: %s --cookie=\"UID=xxx;CID=xxx;SEID=xxx\" [--profile main] [--config ~/.115driver/config.toml]\n", os.Args[0])
		os.Exit(1)
	}
	if err := validateOptions(*urlUploadMaxBytes, *downloadMaxBytes, *downloadTimeout); err != nil {
		log.Fatalf("Invalid options: %v", err)
	}

	cr, err := credentialFromCookie(cookieStr)
	if err != nil {
		log.Fatalf("Invalid cookie: %v", err)
	}
	// Create 115 driver client and authenticate
	client := driver.New(driver.UA(driver.UA115Browser)).ImportCredential(cr)

	// Check login status. LoginCheck (passport SSO) is used instead of
	// CookieCheck because the my.115.com status endpoint reports
	// state=false ("老乡未初始化") for accounts without a nickname even
	// when the session is valid.
	if err := client.LoginCheck(); err != nil {
		log.Fatalf("Authentication failed: %v", err)
	}

	// Read config values
	defaultSaveDir := readConfigValue(*configDir, *profile, "default_offline_save_dir")

	// Create and start the MCP server
	s := server.NewServer().
		WithClient(client).
		WithDefaultSaveDir(defaultSaveDir).
		WithLocalRoot(*localRoot).
		WithCloudRoot(*cloudRoot).
		WithDownloadTimeout(*downloadTimeout).
		WithTransferSizeLimits(*urlUploadMaxBytes, *downloadMaxBytes).
		WithDestructiveTools(*allowDestructive)
	if err := s.Start(context.Background()); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}

// readConfigValue reads a config value from the config file for a given profile.
// Returns empty string if the key is not set, config file doesn't exist, or profile is not found.
func readConfigValue(configPath, profile, key string) string {
	path := configPath
	if path == "" {
		if envPath := os.Getenv("DRIVER115_CONFIG"); envPath != "" {
			path = envPath
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				return ""
			}
			path = filepath.Join(home, ".115driver", "config.toml")
		}
	}

	v := viper.New()
	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		return ""
	}

	prof := profile
	if prof == "" {
		if envProfile := os.Getenv("DRIVER115_PROFILE"); envProfile != "" {
			prof = envProfile
		}
	}
	if prof == "" {
		prof = v.GetString("default_profile")
	}
	if prof == "" {
		prof = "main"
	}

	return v.GetString("profiles." + prof + "." + key)
}

func credentialFromCookie(cookie string) (*driver.Credential, error) {
	cr := &driver.Credential{}
	if err := cr.FromCookie(cookie); err != nil {
		return nil, err
	}
	return cr, nil
}

func validateOptions(urlUploadMaxBytes, downloadMaxBytes int64, downloadTimeout time.Duration) error {
	if urlUploadMaxBytes < 0 {
		return fmt.Errorf("url-upload-max-bytes must be >= 0")
	}
	if downloadMaxBytes < 0 {
		return fmt.Errorf("download-max-bytes must be >= 0")
	}
	if downloadTimeout < 0 {
		return fmt.Errorf("download-timeout must be >= 0")
	}
	return nil
}
