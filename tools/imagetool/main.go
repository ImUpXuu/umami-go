// Command imagetool tags a locally stored image and rewrites its runtime
// config (env, workdir, user, entrypoint, cmd, ports, healthcheck, labels).
//
// `crane mutate` can set most of that but not the healthcheck, and the
// deployment needs one (docker compose and any orchestrator use it). This tool
// operates on the local layout crane wrote and re-saves it under a new tag, so
// the whole build stays daemonless.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

type envList []string

func (e *envList) String() string { return strings.Join(*e, ",") }
func (e *envList) Set(v string) error {
	*e = append(*e, v)
	return nil
}

func main() {
	var (
		src     = flag.String("src", "build/image-out/oci", "path to an OCI layout produced by crane append --output")
		tag     = flag.String("tag", "", "tag to store the mutated image under")
		out     = flag.String("o", "build/image-out", "output directory for the image files")
		workdir = flag.String("workdir", "/app", "working directory")
		user    = flag.String("user", "1000:1000", "uid:gid")
		entry   = flag.String("entrypoint", "", "entrypoint (comma-separated for args)")
		cmd     = flag.String("cmd", "", "cmd (comma-separated for args)")
		port    = flag.Int("port", 3000, "exposed port")
		health  = flag.String("healthcheck", "", "healthcheck command")
		tarOut  = flag.String("docker-tar", "", "also write a docker-save tarball here")
		clearCmd = flag.Bool("clear-cmd", false, "drop the base image's Cmd")
	)
	var envs envList
	inspect := flag.String("inspect", "", "print the OCI layout at this path and exit")
	flag.Var(&envs, "env", "KEY=VALUE (repeatable)")
	flag.Parse()
	if *inspect != "" {
		if err := inspectImage(*inspect); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *tag == "" {
		fmt.Fprintln(os.Stderr, "missing --tag")
		os.Exit(2)
	}

	img, err := load(*src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load %s: %v\n", *src, err)
		os.Exit(1)
	}

	cfg, err := img.ConfigFile()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		os.Exit(1)
	}
	c := cfg.Config
	// The base image's PATH/NODE_VERSION/YARN_VERSION stay; our variables are
	// merged in, replacing any base entry with the same key.
	c.Env = mergeEnv(c.Env, envs)
	c.WorkingDir = *workdir
	c.User = *user
	if *entry != "" {
		c.Entrypoint = strings.Split(*entry, ",")
	}
	if *clearCmd {
		c.Cmd = nil
	}
	if *cmd != "" {
		c.Cmd = strings.Split(*cmd, ",")
	}
	if *port > 0 {
		c.ExposedPorts = map[string]struct{}{fmt.Sprintf("%d/tcp", *port): {}}
	}
	if *health != "" {
		c.Healthcheck = &v1.HealthConfig{Test: []string{"CMD-SHELL", *health}, Interval: 10e9, Timeout: 3e9, StartPeriod: 40e9, Retries: 3}
	}
	img, err = mutate.ConfigFile(img, &v1.ConfigFile{
		Architecture: cfg.Architecture, OS: cfg.OS, Variant: cfg.Variant,
		Created: cfg.Created, Author: cfg.Author, Config: c,
		RootFS: cfg.RootFS, History: cfg.History,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "mutate: %v\n", err)
		os.Exit(1)
	}

	ref, err := name.ParseReference(*tag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tag: %v\n", err)
		os.Exit(1)
	}
	p, err := layout.Write(*out, empty.Index)
	if err != nil {
		fmt.Fprintf(os.Stderr, "layout: %v\n", err)
		os.Exit(1)
	}
	if err := p.AppendImage(img, layout.WithAnnotations(map[string]string{
		"org.opencontainers.image.ref.name": ref.Name(),
	})); err != nil {
		fmt.Fprintf(os.Stderr, "append: %v\n", err)
		os.Exit(1)
	}
	if *tarOut != "" {
		if err := tarball.WriteToFile(*tarOut, ref, img); err != nil {
			fmt.Fprintf(os.Stderr, "docker tar: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("wrote docker-save tarball %s\n", *tarOut)
	}
	fmt.Printf("wrote %s to %s\n", *tag, *out)
}

func mergeEnv(base []string, adds []string) []string {
	out := append([]string{}, base...)
	for _, kv := range adds {
		k := kv[:strings.IndexByte(kv+"=", '=')]
		replaced := false
		for i, cur := range out {
			if strings.HasPrefix(cur, k+"=") {
				out[i] = kv
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, kv)
		}
	}
	return out
}

// load reads either an OCI layout directory or a docker-save tarball, so the
// script can hand over whatever crane produced without a registry round-trip.
func load(path string) (v1.Image, error) {
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		p, err := layout.FromPath(path)
		if err != nil {
			return nil, err
		}
		ii, err := p.ImageIndex()
		if err != nil {
			return nil, err
		}
		man, err := ii.IndexManifest()
		if err != nil {
			return nil, err
		}
		if len(man.Manifests) == 0 {
			return nil, fmt.Errorf("empty layout")
		}
		return ii.Image(man.Manifests[0].Digest)
	}
	return tarball.ImageFromPath(path, nil)
}

var _ = types.OCILayer
var _ = static.NewLayer
