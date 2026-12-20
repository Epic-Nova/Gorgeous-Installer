package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io/ioutil"
	"os"
	"path/filepath"

	"gorgeous-installer/internal/config"
	"gorgeous-installer/internal/integrationpack"
)

func main() {
	packName := flag.String("pack", "", "Pack name (e.g., 'MyContentPack')")
	packType := flag.String("type", "content", "Pack type: integration-pack, content, code, hybrid, content-example, project-example, or game-feature-example")
	packPath := flag.String("path", "", "Pack directory, or SystemManifest.json for an Integration Pack")
	outputDir := flag.String("output", ".", "Output directory for the pack configuration or Integration Pack ZIP")
	version := flag.String("version", "1.0", "Pack version")
	shaFile := flag.String("sha-file", "", "Optional SHA manifest path for this version")
	thin := flag.Bool("without-requirements", false, "Create an Integration Pack for projects with its required systems already installed")

	flag.Parse()
	if *packType == integrationpack.Kind {
		archive, err := integrationpack.Build(*packPath, *outputDir, !*thin)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(archive)
		return
	}

	if *packName == "" || *packPath == "" {
		fmt.Println("Usage: go run cmd/builder/main.go -pack NAME -type [content|code] -path PACK_PATH [-output OUTPUT_DIR] [-version VERSION]")
		os.Exit(1)
	}

	// Create config
	cfg := &config.Config{
		PackName:    *packName,
		PackType:    *packType,
		InstallPath: "Content",
		AvailableVersions: []config.PackVersion{
			{
				Version: *version,
				Path:    *packPath,
				SHAFile: *shaFile,
			},
		},
	}

	if *packType == "code" {
		cfg.InstallPath = "Source"
	}

	// Save config
	configPath := filepath.Join(*outputDir, "config.json")
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error marshaling config: %v\n", err)
		os.Exit(1)
	}

	if err := ioutil.WriteFile(configPath, data, 0644); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing config: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Config created at: %s\n", configPath)
	fmt.Println("\nConfig contents:")
	fmt.Println(string(data))
}
