package server

import (
	"net/http"

	"haul/internal/handlers"
)

func New() http.Handler {
	mux := http.NewServeMux()

	// 静态资源：no-cache 强制浏览器每次按 Last-Modified 协商，配合模板中的 ?v= 版本号即时生效
	staticFS := http.StripPrefix("/static/", http.FileServer(http.Dir("static")))
	mux.Handle("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		staticFS.ServeHTTP(w, r)
	}))

	// 站点图标：除页面显式声明外，浏览器/书签也会直接请求根路径 /favicon.ico
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, "static/favicon.ico")
	})

	// 页面
	mux.HandleFunc("GET /{$}", handlers.Dashboard)
	mux.HandleFunc("GET /dashboard", handlers.Dashboard)
	mux.HandleFunc("GET /fleet", handlers.FleetPage)
	mux.HandleFunc("GET /drivers", handlers.DriversPage)
	mux.HandleFunc("GET /routes", handlers.RoutesPage)
	mux.HandleFunc("GET /stops", handlers.StopsPage)
	mux.HandleFunc("GET /alerts", handlers.AlertsPage)
	mux.HandleFunc("GET /analytics", handlers.AnalyticsPage)
	mux.HandleFunc("GET /settings", handlers.SettingsPage)
	mux.HandleFunc("GET /tracks", handlers.TracksPage)
	mux.HandleFunc("GET /cleaning", handlers.CleaningPage)

	// htmx 片段
	mux.HandleFunc("GET /frag/fleet-list", handlers.FleetList)
	mux.HandleFunc("GET /frag/vehicle-detail", handlers.VehicleDetail)
	mux.HandleFunc("GET /frag/map-overlay", handlers.MapOverlay)
	mux.HandleFunc("GET /frag/top-stats", handlers.TopStats)
	mux.HandleFunc("GET /frag/route-detail", handlers.RouteDetail)
	mux.HandleFunc("GET /frag/track-files", handlers.TrackFilesFrag)
	mux.HandleFunc("GET /frag/track-detail", handlers.TrackDetailFrag)
	mux.HandleFunc("GET /frag/cleaning-list", handlers.CleaningListFrag)
	mux.HandleFunc("GET /frag/cleaning-detail", handlers.CleaningDetailFrag)

	// 操作
	mux.HandleFunc("POST /action/message", handlers.SendMessage)
	mux.HandleFunc("POST /action/reroute", handlers.Reroute)
	mux.HandleFunc("POST /action/mark-stop", handlers.MarkStop)
	mux.HandleFunc("POST /action/resolve-alert", handlers.ResolveAlert)
	mux.HandleFunc("POST /action/save-vehicle", handlers.SaveVehicle)
	mux.HandleFunc("POST /action/delete-vehicle", handlers.DeleteVehicle)
	mux.HandleFunc("POST /action/save-driver", handlers.SaveDriver)
	mux.HandleFunc("POST /action/save-route", handlers.SaveRoute)
	mux.HandleFunc("POST /action/save-settings", handlers.SaveSettings)
	mux.HandleFunc("POST /action/track-import", handlers.TrackImport)
	mux.HandleFunc("POST /action/track-import-dir", handlers.TrackImportServerDir)
	mux.HandleFunc("POST /action/track-delete", handlers.TrackDelete)
	mux.HandleFunc("GET /action/track-export", handlers.TrackExport)

	// API
	mux.HandleFunc("GET /api/search", handlers.SearchAPI)
	mux.HandleFunc("GET /api/live", handlers.LiveAPI)
	mux.HandleFunc("GET /api/map-data", handlers.MapDataAPI)
	mux.HandleFunc("GET /api/track-data", handlers.TrackDataAPI)
	mux.HandleFunc("GET /api/clean-compare", handlers.CleanCompareAPI)

	return mux
}
