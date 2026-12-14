package routes

import (
	"encoding/xml"
	"fmt"
	"strconv"
)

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

// GPX renders the route as a GPX 1.1 track. The points keep their order and
// carry latitude, longitude and elevation; the route name is XML-escaped.
func (r *Route) GPX() ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("no route")
	}
	doc := gpxDocument{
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
