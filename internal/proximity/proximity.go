// Package proximity tells whether a posting is remote and how far it is from a
// home town, using embedded lists of Canadian places and postal prefixes and of
// larger places elsewhere. The data is from GeoNames (CC BY 4.0), rebuilt by
// tools/update-places.sh.
package proximity

import (
	_ "embed"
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

type placeKey struct{ region, name string }

type regionPoint struct {
	region string
	point
}

type gazetteer struct {
	places map[placeKey]point
	// byName holds the first listed place of each name in any province.
	byName map[string]regionPoint
	postal map[string]point
}

var loadGazetteer = sync.OnceValue(func() *gazetteer {
	g := &gazetteer{
		places: map[placeKey]point{},
		byName: map[string]regionPoint{},
		postal: map[string]point{},
	}
	for line := range strings.Lines(placesTSV) {
		f := fields(line, 4)
		region, name, p := f[0], normalizeName(f[1]), parsePoint(f[2], f[3])
		key := placeKey{region, name}
		if _, ok := g.places[key]; !ok {
			g.places[key] = p
		}
		if _, ok := g.byName[name]; !ok {
			g.byName[name] = regionPoint{region, p}
		}
	}
	for line := range strings.Lines(postalTSV) {
		f := fields(line, 3)
		g.postal[f[0]] = parsePoint(f[1], f[2])
	}
	return g
})

type worldKey struct{ country, region, name string }

type world struct {
	// places holds the first listed place of each name in a country, and in a
	// US state.
	places    map[worldKey]point
	countries map[string]string
}

// loadWorld is separate from loadGazetteer: Canadian postings never need it.
var loadWorld = sync.OnceValue(func() *world {
	w := &world{places: map[worldKey]point{}, countries: map[string]string{}}
	add := func(key worldKey, p point) {
		if _, ok := w.places[key]; !ok {
			w.places[key] = p
		}
	}
	for line := range strings.Lines(worldTSV) {
		f := fields(line, 5)
		country, region, name, p := f[0], f[1], normalizeName(f[2]), parsePoint(f[3], f[4])
		if name == "" {
			continue
		}
		add(worldKey{country: country, name: name}, p)
		if country == countryUS {
			add(worldKey{country, region, name}, p)
		}
	}
	for line := range strings.Lines(countriesTSV) {
		f := fields(line, 2)
		w.countries[strings.TrimPrefix(normalizeName(f[1]), "the ")] = f[0]
	}
	return w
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
	s = parenthesesRE.ReplaceAllString(strings.ToLower(s), " ")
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

// Home is the town distances are measured from.
type Home struct {
	region   string
	lat, lon float64
}

// ParseHome resolves "City, PROVINCE", such as "Ottawa, ON". An empty string
// is no home and returns nil.
func ParseHome(s string) (*Home, error) {
	if s == "" {
		return nil, nil
	}
	if i := strings.LastIndexByte(s, ','); i >= 0 {
		region := strings.TrimSpace(s[i+1:])
		if p, ok := loadGazetteer().places[placeKey{region, normalizeName(s[:i])}]; ok {
			return &Home{region: region, lat: p.lat, lon: p.lon}, nil
		}
	}
	return nil, fmt.Errorf(`home %q is not a known Canadian place; use "City, PROVINCE", such as "Ottawa, ON"`, s)
}

// Assess returns an event's remote and distance_km values, and whether the
// posting is local: remote in Canada, or located in the home province. Only a
// local posting can match a distance filter. A nil Home is valid.
//
// A remote posting with a location in Canada is at distance 0. Any other
// posting is measured to its nearest location in the home province or, without
// one, to its nearest location anywhere.
func (h *Home) Assess(job event.Job) (remote *string, km *float64, local bool) {
	remote = remoteness(job)
	if remote != nil {
		for _, loc := range job.Locations {
			if countryFor(loc, job.Locations[0]) == countryCanada {
				return remote, new(0.0), true
			}
		}
	}
	if h == nil {
		return remote, nil, false
	}
	var inProvince, anywhere *float64
	for _, loc := range job.Locations {
		country := countryFor(loc, job.Locations[0])
		var region string
		var p point
		var ok bool
		switch country {
		case "":
		case countryCanada:
			region, p, ok = locate(loc)
		default:
			p, ok = locateAbroad(loc, country)
		}
		if !ok {
			continue
		}
		d := h.distanceKM(p)
		if anywhere == nil || d < *anywhere {
			anywhere = &d
		}
		if country == countryCanada && region == h.region && (inProvince == nil || d < *inProvince) {
			inProvince = &d
		}
	}
	if remote == nil && inProvince != nil {
		return nil, inProvince, true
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

// countryOf goes by the location's country, else its region, else the country
// name its wording ends with.
func countryOf(loc event.Location) string {
	if loc.Country != nil {
		return *loc.Country
	}
	if loc.Region != nil && canadianRegions[*loc.Region] {
		return countryCanada
	}
	last := loc.Text[strings.LastIndexByte(loc.Text, ',')+1:]
	// A two-letter tail is a state or province code more often than a country.
	if last = strings.TrimSpace(last); len(last) <= 2 {
		return ""
	}
	if code := event.Country(last); code != nil {
		return *code
	}
	return loadWorld().countries[normalizeName(last)]
}

// townName is the location's city, else its wording up to the first comma.
func townName(loc event.Location) string {
	if loc.City != nil {
		return normalizeName(*loc.City)
	}
	town, _, _ := strings.Cut(loc.Text, ",")
	return normalizeName(town)
}

// locateAbroad finds a location outside Canada by town name, preferring the
// stated US state.
func locateAbroad(loc event.Location, country string) (point, bool) {
	w, name := loadWorld(), townName(loc)
	if country == countryUS && loc.Region != nil {
		if p, ok := w.places[worldKey{country, *loc.Region, name}]; ok {
			return p, true
		}
	}
	p, ok := w.places[worldKey{country: country, name: name}]
	return p, ok
}

// locate finds a Canadian location by town name, falling back to its postal
// prefix when the region is known.
func locate(loc event.Location) (region string, p point, ok bool) {
	g := loadGazetteer()
	name := townName(loc)
	if loc.Region == nil {
		found, ok := g.byName[name]
		return found.region, found.point, ok
	}
	region = *loc.Region
	if p, ok = g.places[placeKey{region, name}]; ok {
		return region, p, true
	}
	if loc.PostalCode == nil {
		return region, point{}, false
	}
	code := strings.ToUpper(strings.ReplaceAll(*loc.PostalCode, " ", ""))
	if len(code) < 3 {
		return region, point{}, false
	}
	p, ok = g.postal[code[:3]]
	return region, p, ok
}

// distanceKM is the haversine distance from home to p, rounded to 0.1 km.
func (h *Home) distanceKM(p point) float64 {
	const rad = math.Pi / 180
	sinLat := math.Sin((p.lat - h.lat) * rad / 2)
	sinLon := math.Sin((p.lon - h.lon) * rad / 2)
	a := sinLat*sinLat + math.Cos(h.lat*rad)*math.Cos(p.lat*rad)*sinLon*sinLon
	return math.Round(2*earthRadiusKM*math.Asin(math.Sqrt(a))*10) / 10
}
