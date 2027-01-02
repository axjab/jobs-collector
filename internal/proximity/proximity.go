// Package proximity tells whether a posting is remote and how far it is from
// home, using embedded lists of Canadian places and postal prefixes and of
// places elsewhere. The data is from GeoNames (CC BY 4.0), rebuilt by
// tools/update-places.sh.
package proximity

import (
	_ "embed"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"jobscollector/internal/event"
)

//go:embed places.tsv
var placesTSV string

//go:embed postal.tsv
var postalTSV string

//go:embed world.tsv
var worldTSV string

//go:embed countries.tsv
var countriesTSV string

//go:embed states.tsv
var statesTSV string

const (
	countryCanada = "CA"
	countryUS     = "US"
	earthRadiusKM = 6371
)

var canadianRegions = map[string]bool{
	"AB": true, "BC": true, "MB": true, "NB": true, "NL": true, "NS": true, "NT": true,
	"NU": true, "ON": true, "PE": true, "QC": true, "SK": true, "YT": true,
}

var remoteRE = regexp.MustCompile(`(?i)\bremote|\bwork(ing)?[\s\p{Z}-]+from[\s\p{Z}-]+home\b|\bwfh\b|\btele-?(work|commut)|télétravail|à distance`)

type point struct{ lat, lon float64 }

// place is a listed town with the province or US state it is in; the region is
// empty elsewhere.
type place struct {
	region string
	point
}

// townKey names a town within a region; an empty region is the first listed
// town of that name in the country.
type townKey struct{ region, name string }

type gazetteer struct {
	places map[townKey]place
	postal map[string]point
}

func addFirst(m map[townKey]place, key townKey, p place) {
	if _, ok := m[key]; !ok {
		m[key] = p
	}
}

var loadCanada = sync.OnceValue(func() *gazetteer {
	g := &gazetteer{places: map[townKey]place{}, postal: map[string]point{}}
	for line := range strings.Lines(placesTSV) {
		f := fields(line, 4)
		name := normalizeName(f[1])
		at := place{f[0], parsePoint(f[2], f[3])}
		addFirst(g.places, townKey{at.region, name}, at)
		addFirst(g.places, townKey{name: name}, at)
	}
	for line := range strings.Lines(postalTSV) {
		f := fields(line, 3)
		g.postal[f[0]] = parsePoint(f[1], f[2])
	}
	return g
})

var (
	worldMu sync.Mutex
	// worldTowns holds the countries looked up so far: postings name few.
	worldTowns = map[string]map[townKey]place{}
)

// townsAbroad returns the listed towns of a country other than Canada.
func townsAbroad(country string) map[townKey]place {
	worldMu.Lock()
	defer worldMu.Unlock()
	if towns, ok := worldTowns[country]; ok {
		return towns
	}
	towns := map[townKey]place{}
	prefix := country + "\t"
	for line := range strings.Lines(worldTSV) {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		f := fields(line, 5)
		name := normalizeName(f[2])
		if name == "" {
			continue
		}
		at := place{f[1], parsePoint(f[3], f[4])}
		addFirst(towns, townKey{name: name}, at)
		if at.region != "" {
			addFirst(towns, townKey{at.region, name}, at)
		}
	}
	worldTowns[country] = towns
	return towns
}

type nameTables struct {
	countries    map[string]string // code to name
	countryCodes map[string]string // normalized name to code
	states       map[string]bool   // US state codes
	stateCodes   map[string]string // normalized US state name to code
}

var loadNames = sync.OnceValue(func() *nameTables {
	n := &nameTables{
		countries:    map[string]string{},
		countryCodes: map[string]string{},
		states:       map[string]bool{},
		stateCodes:   map[string]string{},
	}
	for line := range strings.Lines(countriesTSV) {
		f := fields(line, 2)
		n.countries[f[0]] = f[1]
		n.countryCodes[strings.TrimPrefix(normalizeName(f[1]), "the ")] = f[0]
	}
	for line := range strings.Lines(statesTSV) {
		f := fields(line, 2)
		n.states[f[0]] = true
		n.stateCodes[normalizeName(f[1])] = f[0]
	}
	return n
})

func fields(line string, n int) []string {
	f := strings.Split(strings.TrimRight(line, "\r\n"), "\t")
	if len(f) != n {
		panic(fmt.Sprintf("proximity: malformed embedded row %q", line))
	}
	return f
}

func parsePoint(lat, lon string) point {
	a, errLat := strconv.ParseFloat(lat, 64)
	o, errLon := strconv.ParseFloat(lon, 64)
	if errLat != nil || errLon != nil {
		panic(fmt.Sprintf("proximity: malformed embedded coordinates %q %q", lat, lon))
	}
	return point{a, o}
}

var (
	parenthesesRE = regexp.MustCompile(`\([^)]*\)`)
	accents       = map[rune]string{
		'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ä': "a", 'å': "a", 'ā': "a",
		'ç': "c", 'č': "c",
		'è': "e", 'é': "e", 'ê': "e", 'ë': "e", 'ē': "e",
		'ì': "i", 'í': "i", 'î': "i", 'ï': "i", 'ī': "i",
		'ñ': "n",
		'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ö': "o", 'ø': "o", 'ō': "o",
		'ù': "u", 'ú': "u", 'û': "u", 'ü': "u", 'ū': "u",
		'ý': "y", 'ÿ': "y",
		'ł': "l", 'š': "s", 'ž': "z", 'æ': "ae", 'œ': "oe",
	}
)

// normalizeName makes two spellings of a place name comparable.
func normalizeName(s string) string {
	s = strings.ToLower(s)
	if strings.IndexByte(s, '(') >= 0 {
		s = parenthesesRE.ReplaceAllString(s, " ")
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case accents[r] != "":
			b.WriteString(accents[r])
		case unicode.Is(unicode.Mn, r):
		default:
			b.WriteByte(' ')
		}
	}
	words := strings.Fields(b.String())
	for i, w := range words {
		switch w {
		case "st":
			words[i] = "saint"
		case "ste":
			words[i] = "sainte"
		}
	}
	return strings.Join(words, " ")
}

// Settings is the configured home. The zero value means no home.
type Settings struct {
	Lat *float64 `json:"lat"`
	Lon *float64 `json:"lon"`
	// Country is an ISO 3166-1 alpha-2 code; remote jobs there are at 0 km.
	Country string `json:"country"`
	// Region optionally limits on-site jobs to a Canadian province or US state.
	Region string `json:"region"`
}

// Home is where distances are measured from.
type Home struct {
	point
	country, region string
	countryName     string
}

// NewHome validates s. The zero Settings is no home and returns nil.
func NewHome(s Settings) (*Home, error) {
	if s == (Settings{}) {
		return nil, nil
	}
	if s.Lat == nil || s.Lon == nil || s.Country == "" {
		return nil, errors.New("home: lat, lon and country are required")
	}
	if !(*s.Lat >= -90 && *s.Lat <= 90 && *s.Lon >= -180 && *s.Lon <= 180) {
		return nil, errors.New("home: lat must be between -90 and 90 and lon between -180 and 180")
	}
	names := loadNames()
	name, ok := names.countries[s.Country]
	if !ok {
		return nil, fmt.Errorf("home: country %q is not an ISO 3166-1 alpha-2 code, such as CA or US", s.Country)
	}
	if s.Region != "" {
		switch s.Country {
		case countryCanada:
			ok = canadianRegions[s.Region]
		case countryUS:
			ok = names.states[s.Region]
		default:
			return nil, errors.New("home: region is only supported for CA and US")
		}
		if !ok {
			return nil, fmt.Errorf("home: region %q is not a province or state code of %s", s.Region, s.Country)
		}
	}
	return &Home{point{*s.Lat, *s.Lon}, s.Country, s.Region, name}, nil
}

// Outside words why an on-site or remote posting is not local, such as
// "outside ON and not remote in Canada". A nil Home returns "".
func (h *Home) Outside() string {
	if h == nil {
		return ""
	}
	area := h.region
	if area == "" {
		area = h.countryName
	}
	return "outside " + area + " and not remote in " + h.countryName
}

// Assess returns an event's remote and distance_km values, and whether the
// posting is local: remote in the home country, or located in the home region
// (the home country when no region is set). Only a local posting can match a
// distance filter. A nil Home is valid.
//
// A remote posting with a location in the home country is at distance 0. Any
// other posting is measured to its nearest local location or, without one, to
// its nearest location anywhere.
func (h *Home) Assess(job event.Job) (remote *string, km *float64, local bool) {
	remote = remoteness(job)
	if h == nil {
		return remote, nil, false
	}
	if remote != nil {
		for _, loc := range job.Locations {
			if countryFor(loc, job.Locations[0]) == h.country {
				return remote, new(0.0), true
			}
		}
	}
	var nearby, anywhere *float64
	for _, loc := range job.Locations {
		country := countryFor(loc, job.Locations[0])
		if country == "" {
			continue
		}
		at, ok := locate(loc, country)
		if !ok {
			continue
		}
		d := h.distanceKM(at.point)
		if anywhere == nil || d < *anywhere {
			anywhere = &d
		}
		if country == h.country && (h.region == "" || at.region == h.region) && (nearby == nil || d < *nearby) {
			nearby = &d
		}
	}
	if remote == nil && nearby != nil {
		return nil, nearby, true
	}
	return remote, anywhere, false
}

func remoteness(job event.Job) *string {
	if job.WorkMode != nil && *job.WorkMode == event.WorkModeRemote {
		return new(event.RemoteConfirmed)
	}
	mentioned := remoteRE.MatchString(job.Title) ||
		job.Description != nil && remoteRE.MatchString(*job.Description)
	for i := 0; !mentioned && i < len(job.Locations); i++ {
		mentioned = remoteRE.MatchString(job.Locations[i].Text)
	}
	if mentioned {
		return new(event.RemotePossible)
	}
	return nil
}

// countryFor is the location's country, else that of the posting's first
// location: some sources list extra locations as bare city names.
func countryFor(loc, first event.Location) string {
	if country := countryOf(loc); country != "" {
		return country
	}
	return countryOf(first)
}

// countryOf goes by the location's country, else its Canadian region, else the
// country, province or state name its wording ends with, else its US region.
func countryOf(loc event.Location) string {
	if loc.Country != nil {
		return *loc.Country
	}
	if loc.Region != nil && canadianRegions[*loc.Region] {
		return countryCanada
	}
	names := loadNames()
	last := strings.TrimSpace(loc.Text[strings.LastIndexByte(loc.Text, ',')+1:])
	// A two-letter tail is a state or province code more often than a country,
	// and "Georgia" the US state more often than the country.
	if len(last) > 2 {
		name := normalizeName(last)
		if _, ok := names.stateCodes[name]; ok {
			return countryUS
		}
		if event.Province(last) != nil {
			return countryCanada
		}
		if code := event.Country(last); code != nil {
			return *code
		}
		if code, ok := names.countryCodes[name]; ok {
			return code
		}
	}
	if loc.Region != nil && names.states[*loc.Region] {
		return countryUS
	}
	return ""
}

// townName is the location's city, else its wording up to the first comma.
func townName(loc event.Location) string {
	if loc.City != nil {
		return normalizeName(*loc.City)
	}
	town, _, _ := strings.Cut(loc.Text, ",")
	return normalizeName(town)
}

// usState is the state a US location states, as a region code or by name after
// the town; empty when it states none.
func usState(loc event.Location) string {
	names := loadNames()
	if loc.Region != nil && names.states[*loc.Region] {
		return *loc.Region
	}
	_, rest, _ := strings.Cut(loc.Text, ",")
	for part := range strings.SplitSeq(rest, ",") {
		if code, ok := names.stateCodes[normalizeName(part)]; ok {
			return code
		}
	}
	return ""
}

// locate finds a location by town name within its stated province or state. A
// Canadian location with a region falls back to its postal prefix.
func locate(loc event.Location, country string) (place, bool) {
	name := townName(loc)
	switch country {
	case countryCanada:
		g := loadCanada()
		var region string
		if loc.Region != nil {
			region = *loc.Region
		}
		if at, ok := g.places[townKey{region, name}]; ok {
			return at, true
		}
		if region == "" || loc.PostalCode == nil {
			return place{}, false
		}
		code := strings.ToUpper(strings.ReplaceAll(*loc.PostalCode, " ", ""))
		if len(code) < 3 {
			return place{}, false
		}
		p, ok := g.postal[code[:3]]
		return place{region, p}, ok
	case countryUS:
		at, ok := townsAbroad(country)[townKey{usState(loc), name}]
		return at, ok
	default:
		at, ok := townsAbroad(country)[townKey{name: name}]
		return at, ok
	}
}

// distanceKM is the haversine distance from home to p, rounded to 0.1 km.
func (h *Home) distanceKM(p point) float64 {
	const rad = math.Pi / 180
	sinLat := math.Sin((p.lat - h.lat) * rad / 2)
	sinLon := math.Sin((p.lon - h.lon) * rad / 2)
	a := sinLat*sinLat + math.Cos(h.lat*rad)*math.Cos(p.lat*rad)*sinLon*sinLon
	return math.Round(2*earthRadiusKM*math.Asin(math.Sqrt(a))*10) / 10
}
