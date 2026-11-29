package main

import (
	"encoding/json"
	"os"

	"github.com/google/go-containerregistry/pkg/v1/layout"
)

// inspectImage prints the OCI layout's manifest and config so the build script
// (and a human) can verify what was produced without a registry.
func inspectImage(path string) error {
	p, err := layout.FromPath(path)
	if err != nil {
		return err
	}
	ii, err := p.ImageIndex()
	if err != nil {
		return err
	}
	man, err := ii.IndexManifest()
	if err != nil {
		return err
	}
	out := map[string]any{"manifests": man.Manifests}
	if len(man.Manifests) > 0 {
		img, err := ii.Image(man.Manifests[0].Digest)
		if err != nil {
			return err
		}
		cf, err := img.ConfigFile()
		if err != nil {
			return err
		}
		layers, err := img.Layers()
		if err != nil {
			return err
		}
		sizes := []int64{}
		var total int64
		for _, l := range layers {
			mt, _ := l.MediaType()
			sz, _ := l.Size()
			sizes = append(sizes, sz)
			total += sz
			_ = mt
		}
		out["config"] = cf.Config
		out["architecture"] = cf.Architecture
		out["os"] = cf.OS
		out["layerSizes"] = sizes
		out["totalSizeBytes"] = total
		out["layerCount"] = len(layers)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
