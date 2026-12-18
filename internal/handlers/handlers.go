package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"haul/internal/models"
)

var T *template.Template

func InitTemplates() error {
	funcs := template.FuncMap{
		"pct": Pct, "lower": Lower, "now": Now, "datelabel": DateLabel,
		"add": func(a, b int) int { return a + b },
		"sub": func(a, b int) int { return a - b },
		"mul": func(a, b int) int { return a * b },
		"div": func(a, b int) int {
			if b == 0 {
				return 0
			}
			return a / b
		},
		"fnum":        func(f float64) string { return fmt.Sprintf("%.1f", f) },
		"addf":        func(a float64, b int) float64 { return a + float64(b) },
		"subf":        func(a float64, b int) float64 { return a - float64(b) },
		"statuscolor": statusColor,
		"statusLabel": func(s string) string {
			return map[string]string{"moving": "行驶中", "delayed": "延误", "idle": "空闲", "returning": "返程中",
				"active": "进行中", "planned": "计划中", "completed": "已完成", "pending": "待送达", "delivered": "已送达",
				"failed": "失败", "on_duty": "当班", "off_duty": "休班", "suspended": "停职",
				"critical": "严重", "warning": "警告", "info": "提示"}[s]
		},
		"statusClass": func(s string) string {
			return map[string]string{"moving": "moving", "active": "moving", "on_duty": "moving", "delivered": "moving",
				"delayed": "delayed", "warning": "delayed", "failed": "delayed", "idle": "idle", "planned": "idle",
				"off_duty": "idle", "pending": "idle", "info": "idle", "returning": "idle", "completed": "idle"}[s]
		},
		"typeLabel": func(s string) string {
			return map[string]string{"departed": "出发", "delivered": "送达", "delayed": "延误", "fuel": "油量",
				"enroute": "在途", "reroute": "改线", "message": "消息"}[s]
		},
		"json":        func(v interface{}) string { b, _ := json.Marshal(v); return string(b) },
		"list":        func(vals ...int) []int { return vals },
		"trackrange":  FormatTrackRange,
		"duration":    formatTripDuration,
		"shortaddr":   shortAddress,
		"trackgroups": GroupTrackFiles,
		"km":          func(f float64) string { return fmt.Sprintf("%.1f", f) },
		"idx":         func(i int) int { return i + 1 },
		"plateshort":  PlateShort,
		"slice":       func(vals ...string) []string { return vals },
		"num":         formatIntComma,
		"pctOf":       pctOf,
		"reasonLabel": func(s string) string {
			return map[string]string{"drift": "往返漂移", "jump": "位移跳变", "odo-back": "里程表倒流", "time-empty": "时间为空"}[s]
		},
		"clock": func(s string) string {
			if s == "" {
				return "—"
			}
			if len(s) >= 19 {
				return s[11:19]
			}
			return s
		},
		// 静态资源带修改时间版本号，避免浏览器沿用旧缓存
		"asset": func(p string) string {
			if fi, err := os.Stat(strings.TrimPrefix(p, "/")); err == nil {
				return fmt.Sprintf("%s?v=%d", p, fi.ModTime().Unix())
			}
			return p
		},
	}
	var err error
	T, err = template.New("").Funcs(funcs).ParseGlob("templates/layouts/*.html")
	if err != nil {
		return err
	}
	_, err = T.ParseGlob("templates/pages/*.html")
	if err != nil {
		return err
	}
	_, err = T.ParseGlob("templates/partials/*.html")
	return err
}

var pageNames = map[string]bool{"dashboard": true, "fleet": true, "drivers": true, "routes": true, "stops": true, "alerts": true, "analytics": true, "settings": true, "tracks": true, "cleaning": true}

func render(w http.ResponseWriter, name string, data interface{}) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// 动态页面与 htmx 片段一律不缓存，避免浏览器保留旧 DOM/旧片段
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	if pageNames[name] {
		var buf bytes.Buffer
		if err := T.ExecuteTemplate(&buf, name, data); err != nil {
			log.Printf("template %s: %v", name, err)
			http.Error(w, err.Error(), 500)
			return
		}
		pd, ok := data.(pageData)
		if !ok {
			http.Error(w, "invalid page data", 500)
			return
		}
		pd.Content = template.HTML(buf.String())
		if err := T.ExecuteTemplate(w, "layout", pd); err != nil {
			log.Printf("layout: %v", err)
		}
		return
	}
	if err := T.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("template %s: %v", name, err)
		http.Error(w, err.Error(), 500)
	}
}

func renderJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	_ = json.NewEncoder(w).Encode(v)
}

// setToast 通过 HX-Trigger 触发前端 toast 提示。
// HTTP 响应头按 ISO-8859-1 传输，直接写中文会被浏览器按 latin-1 解码成乱码，
// 因此这里先做百分号编码（纯 ASCII），由前端 decodeURIComponent 还原。
func setToast(w http.ResponseWriter, msg string) {
	b, err := json.Marshal(map[string]string{"toast": url.PathEscape(msg)})
	if err != nil {
		return
	}
	w.Header().Set("HX-Trigger", string(b))
}

type pageData struct {
	Content    template.HTML
	Title      string
	Page       string
	Stats      models.Stats
	Vehicles   []models.Vehicle
	Vehicle    models.Vehicle
	Route      models.Route
	Stops      []models.Stop
	Routes     []models.Route
	Drivers    []models.Driver
	Alerts     []models.Alert
	Events     []models.Event
	Messages   []models.Message
	SelectedID int64
	Filter     string
	Query      string
	DateLabel  string

	// 车辆轨迹
	TrackFiles   []TrackFile
	TrackFile    TrackFile
	TrackPoints  []TrackPoint
	TrackTotal   int
	TrackLimit   int
	TrackSummary TrackStats
	TrackPlates  []map[string]interface{}
	TrackDaily   []DayBucket

	// 轨迹清洗对比
	CleanSegments []CleanSegment
	CleanReasons  CleanReasonCounts
}

// formatIntComma 整数千分位格式：12345 -> 12,345
func formatIntComma(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	pre := len(s) % 3
	if pre > 0 {
		b.WriteString(s[:pre])
		if len(s) > pre {
			b.WriteByte(',')
		}
	}
	for i := pre; i < len(s); i += 3 {
		b.WriteString(s[i : i+3])
		if i+3 < len(s) {
			b.WriteByte(',')
		}
	}
	return b.String()
}

// pctOf 占比显示，如 439/4000 -> 11.0%
func pctOf(part, total int) string {
	if total <= 0 {
		return "0.0%"
	}
	return fmt.Sprintf("%.1f%%", float64(part)*100/float64(total))
}

// Dashboard 主仪表盘
func Dashboard(w http.ResponseWriter, r *http.Request) {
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
	alerts, _ := Alerts(8)
	render(w, "dashboard", pageData{
		Title: "实时调度", Page: "dashboard", Stats: Stats(), Vehicles: vehicles,
		Vehicle: v, Stops: stops, Alerts: alerts, SelectedID: selectedID, DateLabel: DateLabel(),
	})
}

// FleetList htmx 车队列表片段（支持过滤与搜索）
func FleetList(w http.ResponseWriter, r *http.Request) {
	vehicles, _ := AllVehicles()
	filter := r.URL.Query().Get("filter")
	query := strings.ToLower(r.URL.Query().Get("q"))
	var out []models.Vehicle
	for _, v := range vehicles {
		if filter != "" && filter != "all" && v.Status != filter {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(v.Code+" "+v.Driver.Name+" "+v.Model+" "+v.Plate), query) {
			continue
		}
		out = append(out, v)
	}
	render(w, "fleet-list", pageData{Vehicles: out, Filter: filter, Query: query, SelectedID: int64(1)})
}

// VehicleDetail htmx 车辆详情面板
func VehicleDetail(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("v"), 10, 64)
	v, err := VehicleByID(id)
	if err != nil {
		http.Error(w, "vehicle not found", 404)
		return
	}
	stops, _ := StopsByRoute(v.RouteID)
	msgs, _ := Messages(v.ID)
	render(w, "vehicle-detail", pageData{Vehicle: v, Stops: stops, Messages: msgs})
}

// MapOverlay htmx 地图标记（轮询刷新）
func MapOverlay(w http.ResponseWriter, r *http.Request) {
	vehicles, _ := AllVehicles()
	selectedID := int64(1)
	if id, err := strconv.ParseInt(r.URL.Query().Get("v"), 10, 64); err == nil && id > 0 {
		selectedID = id
	}
	v, err := VehicleByID(selectedID)
	if err != nil && len(vehicles) > 0 {
		v = vehicles[0]
	}
	stops, _ := StopsByRoute(v.RouteID)
	render(w, "map-overlay", pageData{Vehicles: vehicles, SelectedID: selectedID, Vehicle: v, Stops: stops})
}

// TopStats htmx 顶部统计
func TopStats(w http.ResponseWriter, r *http.Request) {
	render(w, "top-stats", pageData{Stats: Stats(), DateLabel: DateLabel()})
}

// FleetPage 车队管理页
func FleetPage(w http.ResponseWriter, r *http.Request) {
	vehicles, _ := AllVehicles()
	render(w, "fleet", pageData{Title: "车队管理", Page: "fleet", Stats: Stats(), Vehicles: vehicles, DateLabel: DateLabel()})
}

// DriversPage 司机页
func DriversPage(w http.ResponseWriter, r *http.Request) {
	drivers, _ := AllDrivers()
	render(w, "drivers", pageData{Title: "司机管理", Page: "drivers", Stats: Stats(), Drivers: drivers, DateLabel: DateLabel()})
}

// RoutesPage 路线页
func RoutesPage(w http.ResponseWriter, r *http.Request) {
	routes, _ := AllRoutes()
	render(w, "routes", pageData{Title: "线路管理", Page: "routes", Stats: Stats(), Routes: routes, DateLabel: DateLabel()})
}

// RouteDetail htmx 路线详情（站点时间线）
func RouteDetail(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	stops, _ := StopsByRoute(id)
	var route models.Route
	_ = q().QueryRow(`SELECT r.id, r.code, r.name, COALESCE(v.code,''), r.status, r.progress, COALESCE(r.eta,'')
		FROM routes r LEFT JOIN vehicles v ON v.id=r.vehicle_id WHERE r.id=?`, id).Scan(&route.ID, &route.Code, &route.Name, &route.VehicleCode, &route.Status, &route.Progress, &route.ETA)
	render(w, "route-detail", pageData{Route: models.Route{ID: route.ID, Code: route.Code, Name: route.Name, VehicleCode: route.VehicleCode, Status: route.Status, Progress: route.Progress, ETA: route.ETA}, Stops: stops})
}

// StopsPage 站点页
func StopsPage(w http.ResponseWriter, r *http.Request) {
	routes, _ := AllRoutes()
	routeID := int64(1)
	if id, err := strconv.ParseInt(r.URL.Query().Get("route"), 10, 64); err == nil && id > 0 {
		routeID = id
	}
	stops, _ := StopsByRoute(routeID)
	var route models.Route
	for _, rt := range routes {
		if rt.ID == routeID {
			route = rt
			break
		}
	}
	render(w, "stops", pageData{Title: "配送站点", Page: "stops", Stats: Stats(), Stops: stops, Routes: routes, Route: route, SelectedID: routeID, DateLabel: DateLabel()})
}

// AlertsPage 告警页
func AlertsPage(w http.ResponseWriter, r *http.Request) {
	alerts, _ := Alerts(100)
	events, _ := Events(20)
	render(w, "alerts", pageData{Title: "告警中心", Page: "alerts", Stats: Stats(), Alerts: alerts, Events: events, DateLabel: DateLabel()})
}

// AnalyticsPage 分析页
func AnalyticsPage(w http.ResponseWriter, r *http.Request) {
	routes, _ := AllRoutes()
	vehicles, _ := AllVehicles()
	render(w, "analytics", pageData{Title: "数据分析", Page: "analytics", Stats: Stats(), Routes: routes, Vehicles: vehicles, DateLabel: DateLabel()})
}

// SettingsPage 设置页
func SettingsPage(w http.ResponseWriter, r *http.Request) {
	render(w, "settings", pageData{Title: "系统设置", Page: "settings", Stats: Stats(), DateLabel: DateLabel()})
}

// SendMessage 发送消息 + OOB 刷新对话
func SendMessage(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.FormValue("vehicle_id"), 10, 64)
	text := strings.TrimSpace(r.FormValue("text"))
	if text != "" {
		_, _ = q().Exec(`INSERT INTO messages (vehicle_id, text, sender, created_at) VALUES (?,?,?,?)`, id, text, "dispatcher", Now())
		_, _ = q().Exec(`INSERT INTO events (vehicle_id, type, message, created_at) VALUES (?,?,?,?)`, id, "message", "已向司机发送消息："+text, Now())
	}
	msgs, _ := Messages(id)
	w.Header().Set("HX-Trigger", "message-sent")
	render(w, "conversation", pageData{Messages: msgs, Vehicle: models.Vehicle{ID: id}})
}

// Reroute 重新规划路线
func Reroute(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.FormValue("vehicle_id"), 10, 64)
	_, _ = q().Exec(`UPDATE routes SET status='active', progress=0, reversed=1-reversed WHERE vehicle_id=?`, id)
	_, _ = q().Exec(`UPDATE vehicles SET eta='14:56' WHERE id=?`, id)
	_, _ = q().Exec(`INSERT INTO events (vehicle_id, type, message, created_at) VALUES (?,?,?,?)`, id, "reroute", "线路已重新规划 · 改走长安街", Now())
	v, err := VehicleByID(id)
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	stops, _ := StopsByRoute(v.RouteID)
	msgs, _ := Messages(v.ID)
	setToast(w, "线路已重新规划 · 预计 14:56 到达")
	render(w, "vehicle-detail", pageData{Vehicle: v, Stops: stops, Messages: msgs})
}

// MarkStop 标记站点状态
func MarkStop(w http.ResponseWriter, r *http.Request) {
	stopID, _ := strconv.ParseInt(r.FormValue("stop_id"), 10, 64)
	status := r.FormValue("status")
	if status == "" {
		status = "delivered"
	}
	var routeID, vehicleID int64
	_ = q().QueryRow(`SELECT route_id FROM stops WHERE id=?`, stopID).Scan(&routeID)
	_ = q().QueryRow(`SELECT vehicle_id FROM routes WHERE id=?`, routeID).Scan(&vehicleID)
	_, _ = q().Exec(`UPDATE stops SET status=?, delivered_at=CASE WHEN ?='delivered' THEN ? ELSE delivered_at END WHERE id=?`, status, status, Now(), stopID)
	_, _ = q().Exec(`INSERT INTO events (vehicle_id, type, message, created_at) VALUES (?,?,?,?)`, vehicleID, status, fmt.Sprintf("站点 #%d 标记为%s", stopID, map[string]string{"delivered": "已送达", "failed": "失败", "skipped": "跳过"}[status]), Now())
	v, err := VehicleByID(vehicleID)
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	stops, _ := StopsByRoute(v.RouteID)
	msgs, _ := Messages(v.ID)
	setToast(w, "站点状态已更新")
	render(w, "vehicle-detail", pageData{Vehicle: v, Stops: stops, Messages: msgs})
}

// ResolveAlert 处理告警
func ResolveAlert(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	_, _ = q().Exec(`UPDATE alerts SET resolved=1 WHERE id=?`, id)
	alerts, _ := Alerts(100)
	setToast(w, "告警已处理")
	render(w, "alert-list", pageData{Alerts: alerts})
}

// CRUD 车辆
func SaveVehicle(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	code := strings.TrimSpace(r.FormValue("code"))
	model := strings.TrimSpace(r.FormValue("model"))
	plate := strings.TrimSpace(r.FormValue("plate"))
	status := r.FormValue("status")
	if code == "" || model == "" {
		http.Error(w, "code and model required", 400)
		return
	}
	if id > 0 {
		_, _ = q().Exec(`UPDATE vehicles SET code=?, model=?, plate=?, status=? WHERE id=?`, code, model, plate, status, id)
	} else {
		_, _ = q().Exec(`INSERT INTO vehicles (code, model, plate, status, x, y, last_seen) VALUES (?,?,?,?,?,?,?)`, code, model, plate, status, 500, 350, Now())
	}
	vehicles, _ := AllVehicles()
	setToast(w, "车辆已保存")
	render(w, "fleet-table", pageData{Vehicles: vehicles})
}

func DeleteVehicle(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	_, _ = q().Exec(`DELETE FROM vehicles WHERE id=?`, id)
	vehicles, _ := AllVehicles()
	setToast(w, "车辆已删除")
	render(w, "fleet-table", pageData{Vehicles: vehicles})
}

// CRUD 司机
func SaveDriver(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	name := strings.TrimSpace(r.FormValue("name"))
	phone := strings.TrimSpace(r.FormValue("phone"))
	status := r.FormValue("status")
	if name == "" {
		http.Error(w, "name required", 400)
		return
	}
	if id > 0 {
		_, _ = q().Exec(`UPDATE drivers SET name=?, phone=?, status=? WHERE id=?`, name, phone, status, id)
	} else {
		_, _ = q().Exec(`INSERT INTO drivers (name, phone, status, avatar, avatar_bg, joined_at) VALUES (?,?,?,?,?,?)`, name, phone, status, string(name[0]), "#5D6B63", Now())
	}
	drivers, _ := AllDrivers()
	setToast(w, "司机已保存")
	render(w, "driver-table", pageData{Drivers: drivers})
}

// CRUD 路线
func SaveRoute(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	code := strings.TrimSpace(r.FormValue("code"))
	name := strings.TrimSpace(r.FormValue("name"))
	vehicleID, _ := strconv.ParseInt(r.FormValue("vehicle_id"), 10, 64)
	status := r.FormValue("status")
	if code == "" {
		http.Error(w, "code required", 400)
		return
	}
	if id > 0 {
		_, _ = q().Exec(`UPDATE routes SET code=?, name=?, vehicle_id=?, status=? WHERE id=?`, code, name, vehicleID, status, id)
	} else {
		_, _ = q().Exec(`INSERT INTO routes (code, name, vehicle_id, status, started_at, eta) VALUES (?,?,?,?,?,?)`, code, name, vehicleID, status, Now(), "—")
	}
	routes, _ := AllRoutes()
	setToast(w, "线路已保存")
	render(w, "route-table", pageData{Routes: routes})
}

// SaveSettings 设置保存（演示：返回成功提示）
func SaveSettings(w http.ResponseWriter, r *http.Request) {
	setToast(w, "设置已保存")
	w.WriteHeader(204)
}

// SearchAPI 全局搜索
func SearchAPI(w http.ResponseWriter, r *http.Request) {
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	vehicles, _ := AllVehicles()
	results := []map[string]string{}
	for _, v := range vehicles {
		if query == "" || strings.Contains(strings.ToLower(v.Code+" "+v.Driver.Name+" "+v.Model+" "+v.Plate), query) {
			results = append(results, map[string]string{"id": fmt.Sprint(v.ID), "label": v.Code, "sub": v.Driver.Name + " · " + v.Model, "type": "vehicle"})
		}
	}
	if len(results) > 8 {
		results = results[:8]
	}
	renderJSON(w, results)
}

// LiveAPI 实时车辆位置 JSON（供地图轮询/扩展）
func LiveAPI(w http.ResponseWriter, r *http.Request) {
	vehicles, _ := AllVehicles()
	out := make([]map[string]interface{}, 0, len(vehicles))
	for _, v := range vehicles {
		out = append(out, map[string]interface{}{
			"id": v.ID, "code": v.Code, "status": v.Status, "x": v.X, "y": v.Y,
			"speed": v.SpeedKmh, "load": v.LoadPct, "fuel": v.FuelPct, "eta": v.ETA,
		})
	}
	renderJSON(w, map[string]interface{}{"vehicles": out, "time": Now(), "stats": Stats()})
}
