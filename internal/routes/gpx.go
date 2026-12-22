package routes

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"niemandsland/internal/fsutil"
	"niemandsland/internal/geo"
)

// MaxGPXPoints caps the number of track points accepted from an uploaded
// GPX file. Real recordings rarely exceed tens of thousands; a file with
// millions of points is either corrupt or an attempt to exhaust memory.
const MaxGPXPoints = 50000

// MaxGPXBytes caps the raw size of an uploaded GPX file.
const MaxGPXBytes = 8 << 20

// ErrNotGPX is returned when an upload is not a GPX document at all.
var ErrNotGPX = errors.New("the file is not a GPX track")

// ErrTooLarge is returned when an upload exceeds MaxGPXBytes.
var ErrTooLarge = errors.New("the GPX file is too large")

// gpxDocument is the small GPX 1.1 subset a planned route needs: one track
// segment with position and elevation, and no invented timestamps.
type gpxDocument struct {
	XMLName  xml.Name `xml:"gpx"`
	Version  string   `xml:"version,attr"`
	Creator  string   `xml:"creator,attr"`
	Xmlns    string   `xml:"xmlns,attr"`
	Metadata struct {
		Name string `xml:"name"`
	} `xml:"metadata"`
	Track struct {
		Name    string `xml:"name"`
		Segment struct {
			Points []gpxPoint `xml:"trkpt"`
		} `xml:"trkseg"`
	} `xml:"trk"`
}

type gpxPoint struct {
	Lat string  `xml:"lat,attr"`
	Lon string  `xml:"lon,attr"`
	Ele float64 `xml:"ele"`
}

// gpxReadPoint is the read side of a track point. Elevation is kept as text
// so a blank or non-numeric <ele> from a consumer device becomes 0 instead
// of failing the whole import.
type gpxReadPoint struct {
	Lat string `xml:"lat,attr"`
	Lon string `xml:"lon,attr"`
	Ele string `xml:"ele"`
}

// GPX renders the route as a GPX 1.1 track. The points keep their order and
// carry latitude, longitude and elevation; the route name is XML-escaped.
func (r *Route) GPX() ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("no route")
	}
	doc := gpxDocument{
		XMLName: xml.Name{Local: "gpx"},
		Version: "1.1",
		Creator: "niemandsland",
		Xmlns:   "http://www.topografix.com/GPX/1/1",
	}
	doc.Metadata.Name = r.Name
	doc.Track.Name = r.Name
	doc.Track.Segment.Points = make([]gpxPoint, len(r.Points))
	for i, p := range r.Points {
		doc.Track.Segment.Points[i] = gpxPoint{
			Lat: strconv.FormatFloat(p.Lat, 'f', 6, 64),
			Lon: strconv.FormatFloat(p.Lon, 'f', 6, 64),
			Ele: p.Ele,
		}
	}
	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode GPX: %w", err)
	}
	out := append([]byte(xml.Header), body...)
	out = append(out, '\n')
	return out, nil
}

// ImportedGPX is the geometry and name parsed from an uploaded GPX file.
type ImportedGPX struct {
	Name   string
	Coords []geo.Coord
}

// ParseGPX reads the track points of a GPX 1.0/1.1 upload. All track
// segments of every track are concatenated in file order, the total point
// count is capped at MaxGPXPoints, coordinates must be inside the WGS84
// range and at least two points are required. The name comes from the
// track, falling back to the metadata name and then to a plain default.
func ParseGPX(r io.Reader) (ImportedGPX, error) {
	raw, err := io.ReadAll(io.LimitReader(r, MaxGPXBytes+1))
	if err != nil {
		return ImportedGPX{}, fmt.Errorf("read GPX: %w", err)
	}
	if len(raw) > MaxGPXBytes {
		return ImportedGPX{}, ErrTooLarge
	}
	// A UTF-8 BOM before the XML declaration is common in GPX exports.
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))

	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.CharsetReader = gpxCharsetReader
	var out ImportedGPX
	haveRoot := false
	rootClosed := false
	trackName, metadataName := "", ""
	var stack []string
	points := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ImportedGPX{}, fmt.Errorf("malformed GPX: %w", err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			// encoding/xml never fetches external entities. Rejecting a DTD
			// or entity declaration outright keeps such files from doing
			// extra work and gives the rider a clear answer. Checking the
			// Directive token (not raw bytes) avoids false positives from
			// CDATA sections and costs no extra allocation.
			d := strings.ToUpper(strings.TrimSpace(string(t)))
			if strings.HasPrefix(d, "DOCTYPE") || strings.HasPrefix(d, "ENTITY") {
				return ImportedGPX{}, ErrNotGPX
			}
		case xml.StartElement:
			if rootClosed {
				return ImportedGPX{}, errors.New("malformed GPX: content after the root element")
			}
			if !haveRoot {
				haveRoot = true
				if t.Name.Local != "gpx" {
					return ImportedGPX{}, ErrNotGPX
				}
			}
			stack = append(stack, t.Name.Local)
			switch t.Name.Local {
			case "name":
				var s string
				if err := dec.DecodeElement(&s, &t); err != nil {
					return ImportedGPX{}, fmt.Errorf("malformed GPX: %w", err)
				}
				stack = stack[:len(stack)-1]
				s = strings.TrimSpace(s)
				parent := ""
				if len(stack) > 0 {
					parent = stack[len(stack)-1]
				}
				if parent == "trk" && trackName == "" && s != "" {
					trackName = s
				}
				if (parent == "metadata" || parent == "gpx") && metadataName == "" && s != "" {
					metadataName = s
				}
			case "trkpt":
				points++
				if points > MaxGPXPoints {
					return ImportedGPX{}, fmt.Errorf("the GPX file has more than %d points", MaxGPXPoints)
				}
				var pt gpxReadPoint
				if err := dec.DecodeElement(&pt, &t); err != nil {
					return ImportedGPX{}, fmt.Errorf("malformed GPX: %w", err)
				}
				stack = stack[:len(stack)-1]
				lat, err := strconv.ParseFloat(strings.TrimSpace(pt.Lat), 64)
				if err != nil {
					return ImportedGPX{}, fmt.Errorf("point %d has no valid latitude", points)
				}
				lon, err := strconv.ParseFloat(strings.TrimSpace(pt.Lon), 64)
				if err != nil {
					return ImportedGPX{}, fmt.Errorf("point %d has no valid longitude", points)
				}
				ele, err := strconv.ParseFloat(strings.TrimSpace(pt.Ele), 64)
				if err != nil || math.IsNaN(ele) || math.IsInf(ele, 0) {
					ele = 0
				}
				if err := geo.ValidateCoord(lat, lon); err != nil {
					return ImportedGPX{}, fmt.Errorf("point %d: %w", points, err)
				}
				out.Coords = append(out.Coords, geo.Coord{Lat: lat, Lon: lon, Ele: ele})
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			if haveRoot && len(stack) == 0 {
				rootClosed = true
			}
		}
	}
	if !haveRoot {
		return ImportedGPX{}, ErrNotGPX
	}
	if len(out.Coords) < 2 {
		return ImportedGPX{}, errors.New("the GPX track needs at least two points")
	}
	name := trackName
	if name == "" {
		name = metadataName
	}
	out.Name = sanitiseGPXName(name)
	return out, nil
}

// gpxCharsetReader accepts UTF-8 and ASCII declarations (the decoder handles
// them natively) and decodes the single-byte Latin-1 family, common in
// older GPX 1.0 exports. Other charsets get a readable error.
func gpxCharsetReader(label string, input io.Reader) (io.Reader, error) {
	switch strings.ToUpper(strings.TrimSpace(label)) {
	case "UTF-8", "UTF8", "US-ASCII", "ASCII":
		return input, nil
	case "ISO-8859-1", "ISO8859-1", "LATIN1", "LATIN-1":
		src, err := io.ReadAll(input)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		buf.Grow(len(src))
		for _, b := range src {
			buf.WriteRune(rune(b))
		}
		return &buf, nil
	}
	return nil, fmt.Errorf("unsupported text encoding %q", label)
}

// sanitiseGPXName bounds a GPX name to the route name limit, collapses
// whitespace and control characters, and falls back to a plain default.
func sanitiseGPXName(raw string) string {
	var b strings.Builder
	space := false
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if !space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	name := strings.TrimSpace(b.String())
	if name == "" {
		return "Imported GPX"
	}
	if utf8.RuneCountInString(name) > fsutil.MaxNameRunes {
		runes := []rune(name)
		name = strings.TrimSpace(string(runes[:fsutil.MaxNameRunes]))
	}
	return name
}
