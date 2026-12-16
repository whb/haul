package models

// Vehicle 车辆
type Vehicle struct {
	ID        int64   `json:"id"`
	Code      string  `json:"code"`
	Model     string  `json:"model"`
	Plate     string  `json:"plate"`
	DriverID  int64   `json:"driver_id"`
	Driver    Driver  `json:"driver"`
	Status    string  `json:"status"` // moving | delayed | idle | returning
	LoadPct   int     `json:"load_pct"`
	SpeedKmh  int     `json:"speed_kmh"`
	FuelPct   int     `json:"fuel_pct"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	RouteID   int64   `json:"route_id"`
	Route     Route   `json:"route"`
	ETA       string  `json:"eta"`
	LastSeen  string  `json:"last_seen"`
	Odometer  int     `json:"odometer"`
	StopsDone int     `json:"stops_done"`
	StopsTotal int    `json:"stops_total"`
	DelayMin  int     `json:"delay_min"`
	Color     string  `json:"color"`
}

// Driver 司机
type Driver struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Phone     string `json:"phone"`
	Email     string `json:"email"`
	Avatar    string `json:"avatar"`    // 首字母或 emoji
	AvatarBg  string `json:"avatar_bg"`
	License   string `json:"license"`
	Status    string `json:"status"`    // on_duty | off_duty | suspended
	JoinedAt  string `json:"joined_at"`
	VehicleID int64  `json:"vehicle_id"`
}

// Route 路线
type Route struct {
	ID           int64  `json:"id"`
	Code         string `json:"code"`
	Name         string `json:"name"`
	VehicleID    int64  `json:"vehicle_id"`
	VehicleCode  string `json:"vehicle_code"`
	Status       string `json:"status"` // active | planned | completed
	Progress     int    `json:"progress"`
	ETA          string `json:"eta"`
	StartedAt    string `json:"started_at"`
	StopsTotal   int    `json:"stops_total"`
	StopsDone    int    `json:"stops_done"`
	DistanceKm   float64 `json:"distance_km"`
	Reversed     bool   `json:"reversed"`
}

// Stop 站点
type Stop struct {
	ID          int64   `json:"id"`
	RouteID     int64   `json:"route_id"`
	RouteCode   string  `json:"route_code"`
	Seq         int     `json:"seq"`
	Name        string  `json:"name"`
	Address     string  `json:"address"`
	Status      string  `json:"status"` // pending | delivered | failed | skipped
	ETA         string  `json:"eta"`
	DeliveredAt string  `json:"delivered_at"`
	Parcels     int     `json:"parcels"`
	Note        string  `json:"note"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
	Lat         float64 `json:"lat"`
	Lng         float64 `json:"lng"`
	Phone       string  `json:"phone"`
}

// Alert 告警
type Alert struct {
	ID        int64  `json:"id"`
	VehicleID int64  `json:"vehicle_id"`
	Vehicle   string `json:"vehicle"`
	Severity  string `json:"severity"` // critical | warning | info
	Title     string `json:"title"`
	Message   string `json:"message"`
	CreatedAt string `json:"created_at"`
	Resolved  bool   `json:"resolved"`
}

// Event 事件
type Event struct {
	ID        int64  `json:"id"`
	VehicleID int64  `json:"vehicle_id"`
	Vehicle   string `json:"vehicle"`
	Type      string `json:"type"`
	Message   string `json:"message"`
	CreatedAt string `json:"created_at"`
}

// Message 司机消息
type Message struct {
	ID        int64  `json:"id"`
	VehicleID int64  `json:"vehicle_id"`
	Text      string `json:"text"`
	From      string `json:"from"` // dispatcher | driver
	CreatedAt string `json:"created_at"`
}

// Stats 全局统计
type Stats struct {
	TotalVehicles int `json:"total_vehicles"`
	Moving        int `json:"moving"`
	Delayed       int `json:"delayed"`
	Idle          int `json:"idle"`
	OnTimePct     int `json:"on_time_pct"`
	Delivered     int `json:"delivered"`
	Planned       int `json:"planned"`
	AvgDelayMin   int `json:"avg_delay_min"`
	ActiveRoutes  int `json:"active_routes"`
	OpenAlerts    int `json:"open_alerts"`
	DriversOnDuty int `json:"drivers_on_duty"`
}
