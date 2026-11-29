// Command loadgen is the stage-7 smoke load generator for /api/send.
//
//	loadgen -url http://127.0.0.1:3200 -website <uuid> -n 5000 -c 100
//
// It reports achieved RPS, the error count and the latency percentiles. Keeping
// it in Go removes the interpreter as the bottleneck: a Python client maxes out
// around a hundred requests per second long before the server does.
package main

import (
	"bytes"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	url := flag.String("url", "http://127.0.0.1:3200", "base URL")
	path := flag.String("path", "/api/send", "request path")
	method := flag.String("method", "POST", "HTTP method")
	cache := flag.String("cache", "", "x-umami-cache token to send with every request (skips the session insert)")
	rate := flag.Int("rate", 0, "paced mode: target requests/second (0 = as fast as possible)")
	website := flag.String("website", "", "website uuid")
	n := flag.Int("n", 5000, "total requests")
	c := flag.Int("c", 100, "concurrent workers")
	flag.Parse()

	body := []byte(fmt.Sprintf(`{"type":"event","payload":{"website":%q,"name":"load","url":"/load","hostname":"load.test"}}`, *website))
	client := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			MaxIdleConnsPerHost: *c,
			TLSClientConfig:     &tls.Config{},
		},
	}

	var seqStart int64
	var (
		mu      sync.Mutex
		lat     = make([]time.Duration, 0, *n)
		errs    int64
		start   = time.Now()
		perWork = *n / *c
		wg      sync.WaitGroup
	)
	// Paced mode: a shared ticket counter releases one request every 1/rate
	// seconds, so the achieved rate is the configured rate (within client noise).
	var tickets int64
	var startedAt time.Time
	if *rate > 0 {
		startedAt = time.Now()
		nTickets := *n
		go func() {
			for k := 0; k < nTickets; k++ {
				target := startedAt.Add(time.Duration(float64(time.Second) * float64(k) / float64(*rate)))
				if d := time.Until(target); d > 0 {
					time.Sleep(d)
				}
				atomic.StoreInt64(&tickets, int64(k+1))
			}
		}()
	}
	for i := 0; i < *c; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := make([]time.Duration, 0, perWork)
			for j := 0; j < perWork; j++ {
				if *rate > 0 {
					// Wait until this worker's request is released.
					seq := atomic.AddInt64(&seqStart, 1)
					for atomic.LoadInt64(&tickets) < seq {
						time.Sleep(200 * time.Microsecond)
					}
				}
				req, _ := http.NewRequest(*method, *url+*path, bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/124.0.0.0 Safari/537.36")
				if *cache != "" {
					req.Header.Set("x-umami-cache", *cache)
				}
				t0 := time.Now()
				resp, err := client.Do(req)
				if err != nil {
					atomic.AddInt64(&errs, 1)
				} else {
					if resp.StatusCode != 200 {
						atomic.AddInt64(&errs, 1)
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
				local = append(local, time.Since(t0))
			}
			mu.Lock()
			lat = append(lat, local...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	p := func(q float64) time.Duration { return lat[int(float64(len(lat)-1)*q)] }
	fmt.Printf("%s: sent %d in %.2fs = %.0f rps, errors %d\n", *url, len(lat), elapsed.Seconds(),
		float64(len(lat))/elapsed.Seconds(), errs)
	fmt.Printf("  p50 %v  p95 %v  p99 %v  max %v\n", p(0.5).Round(time.Millisecond),
		p(0.95).Round(time.Millisecond), p(0.99).Round(time.Millisecond), lat[len(lat)-1].Round(time.Millisecond))
	os.Exit(0)
}
