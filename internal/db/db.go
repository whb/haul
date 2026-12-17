package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

var DB *sql.DB

// Open 打开数据库并初始化表结构
func Open(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}
	database, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	// WAL 模式下允许并发读；保留 busy_timeout 处理写锁
	database.SetMaxOpenConns(8)
	if err := database.Ping(); err != nil {
		return nil, err
	}
	if err := migrate(database); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	DB = database
	return database, nil
}

func migrate(database *sql.DB) error {
	schema := `
CREATE TABLE IF NOT EXISTS drivers (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  phone TEXT,
  email TEXT,
  avatar TEXT,
  avatar_bg TEXT,
  license TEXT,
  status TEXT DEFAULT 'on_duty',
  joined_at TEXT,
  vehicle_id INTEGER DEFAULT 0
);
CREATE TABLE IF NOT EXISTS vehicles (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  code TEXT NOT NULL UNIQUE,
  model TEXT,
  plate TEXT,
  driver_id INTEGER,
  status TEXT DEFAULT 'idle',
  load_pct INTEGER DEFAULT 0,
  speed_kmh INTEGER DEFAULT 0,
  fuel_pct INTEGER DEFAULT 100,
  x REAL DEFAULT 500,
  y REAL DEFAULT 350,
  route_id INTEGER,
  eta TEXT,
  last_seen TEXT,
  odometer INTEGER DEFAULT 0,
  delay_min INTEGER DEFAULT 0,
  FOREIGN KEY (driver_id) REFERENCES drivers(id)
);
CREATE TABLE IF NOT EXISTS routes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  code TEXT NOT NULL UNIQUE,
  name TEXT,
  vehicle_id INTEGER,
  status TEXT DEFAULT 'planned',
  progress INTEGER DEFAULT 0,
  eta TEXT,
  started_at TEXT,
  distance_km REAL DEFAULT 0,
  reversed INTEGER DEFAULT 0,
  FOREIGN KEY (vehicle_id) REFERENCES vehicles(id)
);
CREATE TABLE IF NOT EXISTS stops (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  route_id INTEGER,
  seq INTEGER,
  name TEXT,
  address TEXT,
  status TEXT DEFAULT 'pending',
  eta TEXT,
  delivered_at TEXT,
  parcels INTEGER DEFAULT 1,
  note TEXT,
  x REAL,
  y REAL,
  lat REAL,
  lng REAL,
  phone TEXT,
  FOREIGN KEY (route_id) REFERENCES routes(id)
);
CREATE TABLE IF NOT EXISTS alerts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  vehicle_id INTEGER,
  severity TEXT DEFAULT 'info',
  title TEXT,
  message TEXT,
  created_at TEXT,
  resolved INTEGER DEFAULT 0
);
CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  vehicle_id INTEGER,
  type TEXT,
  message TEXT,
  created_at TEXT
);
CREATE TABLE IF NOT EXISTS messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  vehicle_id INTEGER,
  text TEXT,
  sender TEXT,
  created_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_vehicles_status ON vehicles(status);
CREATE INDEX IF NOT EXISTS idx_stops_route ON stops(route_id, seq);
CREATE INDEX IF NOT EXISTS idx_alerts_resolved ON alerts(resolved);

-- 车辆轨迹（卫星定位）
CREATE TABLE IF NOT EXISTS track_files (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  plate TEXT NOT NULL,
  customer TEXT,
  device_code TEXT,
  source_name TEXT,
  imported_at TEXT,
  point_count INTEGER DEFAULT 0,
  start_time TEXT,
  end_time TEXT,
  distance_km REAL DEFAULT 0,
  max_speed INTEGER DEFAULT 0,
  clean_point_count INTEGER DEFAULT 0,
  removed_count INTEGER DEFAULT 0,
  cleaned_at TEXT,
  clean_version INTEGER DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_track_files_plate ON track_files(plate);

CREATE TABLE IF NOT EXISTS track_points (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  file_id INTEGER NOT NULL,
  seq INTEGER,
  plate TEXT NOT NULL,
  server_time TEXT,
  device_time TEXT,
  speed INTEGER DEFAULT 0,
  direction TEXT,
  odometer REAL DEFAULT 0,
  lng REAL NOT NULL,
  lat REAL NOT NULL,
  address TEXT,
  status TEXT,
  alarm TEXT,
  FOREIGN KEY (file_id) REFERENCES track_files(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_track_points_file ON track_points(file_id, server_time);
CREATE INDEX IF NOT EXISTS idx_track_points_plate ON track_points(plate, server_time);

-- 清洗后的轨迹点（与原始 track_points 分开保存）
CREATE TABLE IF NOT EXISTS track_points_clean (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  file_id INTEGER NOT NULL,
  raw_id INTEGER,
  raw_seq INTEGER,
  seq INTEGER,
  plate TEXT NOT NULL,
  server_time TEXT,
  device_time TEXT,
  speed INTEGER DEFAULT 0,
  direction TEXT,
  odometer REAL DEFAULT 0,
  lng REAL NOT NULL,
  lat REAL NOT NULL,
  address TEXT,
  status TEXT,
  alarm TEXT,
  FOREIGN KEY (file_id) REFERENCES track_files(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_track_points_clean_file ON track_points_clean(file_id, raw_seq);

-- 被剔除的异常点（用于清洗前后对比与审计）
CREATE TABLE IF NOT EXISTS track_removed_points (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  file_id INTEGER NOT NULL,
  raw_id INTEGER,
  raw_seq INTEGER,
  plate TEXT,
  server_time TEXT,
  device_time TEXT,
  speed INTEGER DEFAULT 0,
  direction TEXT,
  odometer REAL DEFAULT 0,
  lng REAL NOT NULL,
  lat REAL NOT NULL,
  address TEXT,
  reason TEXT,
  anchor_raw_seq INTEGER,
  anchor_lng REAL,
  anchor_lat REAL,
  deviation_m REAL DEFAULT 0,
  FOREIGN KEY (file_id) REFERENCES track_files(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_track_removed_file ON track_removed_points(file_id, raw_seq);
`
	if _, err := database.Exec(schema); err != nil {
		return err
	}
	// 兼容已存在的旧库：补充清洗统计字段
	cols := []struct{ name, def string }{
		{"clean_point_count", "INTEGER DEFAULT 0"},
		{"removed_count", "INTEGER DEFAULT 0"},
		{"cleaned_at", "TEXT"},
		{"clean_version", "INTEGER DEFAULT 0"},
	}
	for _, c := range cols {
		if err := addColumnIfMissing(database, "track_files", c.name, c.def); err != nil {
			return err
		}
	}
	// 异常点表补充设备时间列（异常段展示/分组使用设备时间）
	if err := addColumnIfMissing(database, "track_removed_points", "device_time", "TEXT"); err != nil {
		return err
	}
	return nil
}

// addColumnIfMissing 通过 PRAGMA table_info 检查列是否存在，不存在时 ALTER TABLE 添加
func addColumnIfMissing(database *sql.DB, table, column, def string) error {
	rows, err := database.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == column {
			found = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if found {
		return nil
	}
	_, err = database.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, def))
	return err
}

// SeedIfEmpty 在数据为空时填充演示数据
func SeedIfEmpty(database *sql.DB) error {
	var count int
	if err := database.QueryRow("SELECT COUNT(*) FROM vehicles").Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	return seed(database)
}
