package ingest

import (
	"fmt"
	"net"
	"sync"

	"github.com/oschwald/maxminddb-golang"
)

// MaxMindCity is the subset of the GeoLite2-City record detect.ts reads:
// country.iso_code (falling back to registered_country), subdivisions[0].iso_code
// and city.names.en.
type MaxMindCity struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	RegisteredCountry struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"registered_country"`
	Subdivisions []struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"subdivisions"`
	City struct {
		Names map[string]string `maxminddb:"names"`
	} `maxminddb:"city"`
}

// MMDBReader is a lazily-opened, concurrency-safe GeoLite2 reader.
//
// The reference opens the database once per process (a module-level global in
// detect.ts) and never closes it; a lazily populated singleton matches that and
// keeps startup working when the file is absent (the no-DB behaviour).
type MMDBReader struct {
	path string

	once sync.Once
	db   *maxminddb.Reader
	err  error
}

// NewMMDBReader returns a reader for path (empty disables it).
func NewMMDBReader(path string) *MMDBReader { return &MMDBReader{path: path} }

func (r *MMDBReader) open() (*maxminddb.Reader, error) {
	if r == nil || r.path == "" {
		return nil, fmt.Errorf("geolite2: no database configured")
	}
	r.once.Do(func() {
		r.db, r.err = maxminddb.Open(r.path)
	})
	return r.db, r.err
}

// Lookup returns the location for ip and whether a record was found.
// Invalid addresses yield found=false with no error, mirroring maxmind.get()
// returning undefined for an address the database does not know.
func (r *MMDBReader) Lookup(ip string) (Location, bool, error) {
	db, err := r.open()
	if err != nil {
		return Location{}, false, err
	}
	addr := netIP(ip)
	if !addr.IsValid() {
		return Location{}, false, nil
	}
	var rec MaxMindCity
	if err := db.Lookup(net.IP(addr.AsSlice()), &rec); err != nil {
		return Location{}, false, err
	}
	country := rec.Country.ISOCode
	if country == "" {
		country = rec.RegisteredCountry.ISOCode
	}
	var region string
	if len(rec.Subdivisions) > 0 {
		region = rec.Subdivisions[0].ISOCode
	}
	city := rec.City.Names["en"]
	if country == "" && region == "" && city == "" {
		return Location{}, false, nil
	}
	return Location{Country: country, Region: regionCode(country, region), City: city}, true, nil
}

// Verify opens the database eagerly so startup can report a bad GEOLITE_DB_PATH
// instead of failing on the first public request.
func (r *MMDBReader) Verify() error {
	_, err := r.open()
	return err
}

// Close releases the database handle (tests only; the server keeps it open).
func (r *MMDBReader) Close() error {
	if r == nil || r.db == nil {
		return nil
	}
	return r.db.Close()
}
