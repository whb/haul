package handlers

import (
	"net/http"
	"strconv"

	"haul/internal/geo"
)

type mapPoint struct {
	ID      int64   `json:"id"`
	Code    string  `json:"code,omitempty"`
	Seq     int     `json:"seq,omitempty"`
	Name    string  `json:"name,omitempty"`
	Status  string  `json:"status"`
	Lng     float64 `json:"lng"`
	Lat     float64 `json:"lat"`
	Speed   int     `json:"speed"`
	Current bool    `json:"current,omitempty"`
}

// MapDataAPI 供高德地图前端渲染的 JSON 数据：全部车辆 + 选中车辆的站点与路线。
func MapDataAPI(w http.ResponseWriter, r *http.Request) {
	vehicles, _ := AllVehicles()

	selectedID := int64(1)
	if id, err := strconv.ParseInt(r.URL.Query().Get("v"), 10, 64); err == nil && id > 0 {
		selectedID = id
	}
	v, err := VehicleByID(selectedID)
	if err != nil && len(vehicles) > 0 {
		v = vehicles[0]
		selectedID = v.ID
	}
	stops, _ := StopsByRoute(v.RouteID)

	cars := make([]mapPoint, 0, len(vehicles))
	for _, item := range vehicles {
		pos := geo.Pair(item.X, item.Y)
		cars = append(cars, mapPoint{
			ID: item.ID, Code: item.Code, Status: item.Status,
			Lng: pos[0], Lat: pos[1], Speed: item.SpeedKmh,
		})
	}

	route := make([]mapPoint, 0, len(stops))
	for _, s := range stops {
		lng, lat := s.Lng, s.Lat
		if lng == 0 || lat == 0 {
			pos := geo.Pair(s.X, s.Y)
			lng, lat = pos[0], pos[1]
		}
		route = append(route, mapPoint{
			ID: s.ID, Seq: s.Seq, Name: s.Name, Status: s.Status,
			Lng: lng, Lat: lat, Current: s.Seq == 4 && s.Status == "pending",
		})
	}

	center := geo.Center()
	selectedPos := geo.Pair(v.X, v.Y)

	renderJSON(w, map[string]interface{}{
		"center":   center,
		"zoom":     13,
		"selected": selectedID,
		"vehicle": mapPoint{
			ID: v.ID, Code: v.Code, Status: v.Status,
			Lng: selectedPos[0], Lat: selectedPos[1], Speed: v.SpeedKmh,
		},
		"route":    route,
		"vehicles": cars,
		"time":     Now(),
	})
}
