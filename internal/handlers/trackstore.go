package handlers

import (
	"database/sql"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"haul/internal/track"
)

// TrackFile 轨迹文件（一次导入的车辆轨迹）
type TrackFile struct {
	ID         int64
	Plate      string
	Customer   string
	DeviceCode string
	SourceName string
	ImportedAt string
	PointCount int
	StartTime  string
	EndTime    string
	DistanceKm float64
	MaxSpeed   int

	// 里程表首末读数差（公里），无里程表数据时为 0
	OdoDistanceKm float64

	// 行程摘要：起终点地址（优先取清洗后的轨迹点，无清洗结果时回退原始点）
	StartAddress string
	EndAddress   string

	// 清洗统计
	CleanPointCount int
	RemovedCount    int
	CleanedAt       string
	CleanVersion    int
}

// TrackPoint 单个轨迹点
type TrackPoint struct {
	ID         int64
	FileID     int64
	Seq        int
	Plate      string
	ServerTime string
	DeviceTime string
	Speed      int
	Direction  string
	Odometer   float64
	Lng        float64
	Lat        float64
	Address    string
	Status     string
	Alarm      string
}

const trackTimeLayout = "2006-01-02 15:04:05"

// TrackFiles 读取全部轨迹文件
func TrackFiles() ([]TrackFile, error) {
	rows, err := q().Query(`SELECT id, plate, COALESCE(customer,''), COALESCE(device_code,''), COALESCE(source_name,''),
		COALESCE(imported_at,''), COALESCE(point_count,0), COALESCE(start_time,''), COALESCE(end_time,''),
		COALESCE(distance_km,0), COALESCE(max_speed,0),
		COALESCE(clean_point_count,0), COALESCE(removed_count,0), COALESCE(cleaned_at,''), COALESCE(clean_version,0)
		FROM track_files ORDER BY plate, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrackFile
	for rows.Next() {
		var f TrackFile
		if err := rows.Scan(&f.ID, &f.Plate, &f.Customer, &f.DeviceCode, &f.SourceName, &f.ImportedAt,
			&f.PointCount, &f.StartTime, &f.EndTime, &f.DistanceKm, &f.MaxSpeed,
			&f.CleanPointCount, &f.RemovedCount, &f.CleanedAt, &f.CleanVersion); err != nil {
			log.Printf("TrackFiles scan: %v", err)
			continue
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// TrackFileByID 读取单个轨迹文件
func TrackFileByID(id int64) (TrackFile, error) {
	var f TrackFile
	err := q().QueryRow(`SELECT id, plate, COALESCE(customer,''), COALESCE(device_code,''), COALESCE(source_name,''),
		COALESCE(imported_at,''), COALESCE(point_count,0), COALESCE(start_time,''), COALESCE(end_time,''),
		COALESCE(distance_km,0), COALESCE(max_speed,0),
		COALESCE(clean_point_count,0), COALESCE(removed_count,0), COALESCE(cleaned_at,''), COALESCE(clean_version,0)
		FROM track_files WHERE id=?`, id).Scan(&f.ID, &f.Plate, &f.Customer, &f.DeviceCode, &f.SourceName,
		&f.ImportedAt, &f.PointCount, &f.StartTime, &f.EndTime, &f.DistanceKm, &f.MaxSpeed,
		&f.CleanPointCount, &f.RemovedCount, &f.CleanedAt, &f.CleanVersion)
	if err == nil {
		f.StartAddress = trackEndpointAddress(id, false)
		f.EndAddress = trackEndpointAddress(id, true)
		f.OdoDistanceKm = trackOdoDistanceKm(id)
	}
	return f, err
}

// DisplayDistanceKm 展示用里程：优先里程表首末读数差（与回放底部“里程”一致），
// 无里程表读数时回退为导入时按 GPS 点累计的 distance_km。
func (f TrackFile) DisplayDistanceKm() float64 {
	if f.OdoDistanceKm > 0 {
		return f.OdoDistanceKm
	}
	return f.DistanceKm
}

// trackOdoDistanceKm 里程表首末读数差：优先清洗后的轨迹点，无清洗结果时回退原始点
func trackOdoDistanceKm(fileID int64) float64 {
	firstLast := func(table, firstOrder, lastOrder string) (float64, bool) {
		var first, last float64
		if err := q().QueryRow(fmt.Sprintf(`SELECT odometer FROM %s WHERE file_id=? ORDER BY %s LIMIT 1`, table, firstOrder), fileID).Scan(&first); err != nil {
			return 0, false
		}
		if err := q().QueryRow(fmt.Sprintf(`SELECT odometer FROM %s WHERE file_id=? ORDER BY %s LIMIT 1`, table, lastOrder), fileID).Scan(&last); err != nil {
			return 0, false
		}
		if last > first {
			return last - first, true
		}
		return 0, false
	}
	if d, ok := firstLast("track_points_clean", "raw_seq ASC, id ASC", "raw_seq DESC, id DESC"); ok {
		return d
	}
	if d, ok := firstLast("track_points", "id ASC", "id DESC"); ok {
		return d
	}
	return 0
}

// trackEndpointAddress 取轨迹起点/终点地址：优先清洗后的轨迹点，无结果时回退原始点
func trackEndpointAddress(fileID int64, last bool) string {
	var addr string
	cleanSQL := `SELECT COALESCE(address,'') FROM track_points_clean WHERE file_id=? ORDER BY raw_seq, id LIMIT 1`
	if last {
		cleanSQL = `SELECT COALESCE(address,'') FROM track_points_clean WHERE file_id=? ORDER BY raw_seq DESC, id DESC LIMIT 1`
	}
	if err := q().QueryRow(cleanSQL, fileID).Scan(&addr); err == nil {
		if v := strings.TrimSpace(addr); v != "" {
			return v
		}
	}
	rawSQL := `SELECT COALESCE(address,'') FROM track_points WHERE file_id=?
		ORDER BY CASE WHEN COALESCE(device_time,'')<>'' THEN 0 ELSE 1 END, device_time, id LIMIT 1`
	if last {
		rawSQL = `SELECT COALESCE(address,'') FROM track_points WHERE file_id=?
			ORDER BY CASE WHEN COALESCE(device_time,'')<>'' THEN 0 ELSE 1 END, device_time DESC, id DESC LIMIT 1`
	}
	if err := q().QueryRow(rawSQL, fileID).Scan(&addr); err != nil {
		return ""
	}
	return strings.TrimSpace(addr)
}

// formatTripDuration 行程时长：起止设备时间之差，按 天/小时/分钟 展示
func formatTripDuration(start, end string) string {
	s, err1 := time.Parse(trackTimeLayout, strings.TrimSpace(start))
	e, err2 := time.Parse(trackTimeLayout, strings.TrimSpace(end))
	if err1 != nil || err2 != nil || !e.After(s) {
		return "—"
	}
	totalMin := int(e.Sub(s) / time.Minute)
	if totalMin < 1 {
		return "不足1分钟"
	}
	days := totalMin / 1440
	hours := (totalMin % 1440) / 60
	mins := totalMin % 60
	var b strings.Builder
	if days > 0 {
		fmt.Fprintf(&b, "%d天", days)
	}
	if hours > 0 {
		fmt.Fprintf(&b, "%d小时", hours)
	}
	if mins > 0 && days == 0 {
		if hours > 0 {
			fmt.Fprintf(&b, "%d分", mins)
		} else {
			fmt.Fprintf(&b, "%d分钟", mins)
		}
	}
	return b.String()
}

// TrackPoints 默认返回清洗后的轨迹点；无清洗结果时回退到原始点
func TrackPoints(fileID int64) ([]TrackPoint, error) {
	clean, err := TrackCleanPoints(fileID)
	if err == nil && len(clean) > 0 {
		return clean, nil
	}
	return TrackRawPoints(fileID)
}

// TrackRawPoints 读取指定文件的原始轨迹点（按时间升序，导入后的未清洗数据）
func TrackRawPoints(fileID int64) ([]TrackPoint, error) {
	rows, err := q().Query(`SELECT id, file_id, COALESCE(seq,0), plate, COALESCE(server_time,''), COALESCE(device_time,''),
		COALESCE(speed,0), COALESCE(direction,''), COALESCE(odometer,0), lng, lat,
		COALESCE(address,''), COALESCE(status,''), COALESCE(alarm,'')
		FROM track_points WHERE file_id=?
		ORDER BY CASE WHEN COALESCE(device_time,'')<>'' THEN 0 ELSE 1 END, device_time, id`, fileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrackPoint
	for rows.Next() {
		var p TrackPoint
		if err := rows.Scan(&p.ID, &p.FileID, &p.Seq, &p.Plate, &p.ServerTime, &p.DeviceTime,
			&p.Speed, &p.Direction, &p.Odometer, &p.Lng, &p.Lat, &p.Address, &p.Status, &p.Alarm); err != nil {
			log.Printf("TrackPoints scan: %v", err)
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SaveTrackFile 落库一个轨迹文件及其全部轨迹点。
// 同一车牌+来源文件重复导入时先清理旧数据，避免重复。
func SaveTrackFile(f *track.File) (TrackFile, error) {
	st := track.Summarize(f)

	// 先在内存中完成清洗，与原始点分别落库
	rowsData := make([]trackRow, len(f.Points))
	for i, p := range f.Points {
		rowsData[i] = rowFromFilePoint(p)
	}
	cleanResult := track.Clean(cleanInput(rowsData))

	tx, err := q().Begin()
	if err != nil {
		return TrackFile{}, err
	}
	defer func() { _ = tx.Rollback() }()

	// 去重：同车牌同来源文件
	var oldID int64
	err = tx.QueryRow(`SELECT id FROM track_files WHERE plate=? AND source_name=?`, f.Plate, f.SourceName).Scan(&oldID)
	if err == nil && oldID > 0 {
		for _, tbl := range []string{"track_points", "track_points_clean", "track_removed_points"} {
			if _, err := tx.Exec(`DELETE FROM `+tbl+` WHERE file_id=?`, oldID); err != nil {
				return TrackFile{}, err
			}
		}
		if _, err := tx.Exec(`DELETE FROM track_files WHERE id=?`, oldID); err != nil {
			return TrackFile{}, err
		}
	} else if err != nil && err != sql.ErrNoRows {
		return TrackFile{}, err
	}

	startStr, endStr := "", ""
	if !st.Start.IsZero() {
		startStr = st.Start.Format(trackTimeLayout)
	}
	if !st.End.IsZero() {
		endStr = st.End.Format(trackTimeLayout)
	}

	res, err := tx.Exec(`INSERT INTO track_files
		(plate, customer, device_code, source_name, imported_at, point_count, start_time, end_time, distance_km, max_speed)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		f.Plate, f.Customer, f.DeviceCode, f.SourceName, time.Now().Format(trackTimeLayout),
		st.PointCount, startStr, endStr, st.DistanceKm, st.MaxSpeed)
	if err != nil {
		return TrackFile{}, err
	}
	fileID, err := res.LastInsertId()
	if err != nil {
		return TrackFile{}, err
	}

	// 批量插入轨迹点
	stmt, err := tx.Prepare(`INSERT INTO track_points
		(file_id, seq, plate, server_time, device_time, speed, direction, odometer, lng, lat, address, status, alarm)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return TrackFile{}, err
	}
	defer stmt.Close()

	rawIDs := make([]int64, len(f.Points))
	for i, p := range f.Points {
		st1, st2 := "", ""
		if !p.ServerTime.IsZero() {
			st1 = p.ServerTime.Format(trackTimeLayout)
		}
		if !p.DeviceTime.IsZero() {
			st2 = p.DeviceTime.Format(trackTimeLayout)
		}
		res, err := stmt.Exec(fileID, p.Seq, f.Plate, st1, st2, p.Speed, p.Direction,
			p.Odometer, p.Lng, p.Lat, p.Address, p.Status, p.Alarm)
		if err != nil {
			return TrackFile{}, err
		}
		if id, err := res.LastInsertId(); err == nil {
			rawIDs[i] = id
		}
	}
	stmt.Close()

	// 清洗结果与原始点分开保存：track_points_clean / track_removed_points
	if err := insertCleanedRows(tx, fileID, rowsData, rawIDs, cleanResult, time.Now().Format(trackTimeLayout)); err != nil {
		return TrackFile{}, err
	}

	if err := tx.Commit(); err != nil {
		return TrackFile{}, err
	}
	return TrackFileByID(fileID)
}

// DeleteTrackFile 删除轨迹文件及其轨迹点
func DeleteTrackFile(id int64) error {
	tx, err := q().Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, tbl := range []string{"track_points", "track_points_clean", "track_removed_points"} {
		if _, err := tx.Exec(`DELETE FROM `+tbl+` WHERE file_id=?`, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM track_files WHERE id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// TrackStats 轨迹模块汇总统计
type TrackStats struct {
	Files       int
	Points      int
	CleanPoints int
	Removed     int
	Vehicles    int
	Distance    float64
	StartTime   string
	EndTime     string
	ZeroFiles   int // 0 公里轨迹数量（界面按 0.0 公里显示）
}

// ZeroDistanceKm 判定为“0 公里轨迹”的距离阈值：与界面显示（保留 1 位小数）为 0.0 公里一致
const ZeroDistanceKm = 0.05

// IsZeroDistanceTrack 判断轨迹是否属于 0 公里轨迹
func IsZeroDistanceTrack(f TrackFile) bool { return f.DistanceKm < ZeroDistanceKm }

// FilterZeroDistanceTracks 按开关过滤 0 公里轨迹：默认隐藏，showZero 为真时保留
func FilterZeroDistanceTracks(files []TrackFile, showZero bool) []TrackFile {
	if showZero {
		return files
	}
	out := make([]TrackFile, 0, len(files))
	for _, f := range files {
		if !IsZeroDistanceTrack(f) {
			out = append(out, f)
		}
	}
	return out
}

// TrackSummary 汇总统计
func TrackSummary() TrackStats {
	var s TrackStats
	_ = q().QueryRow(`SELECT COUNT(*), COALESCE(SUM(point_count),0), COUNT(DISTINCT plate),
		COALESCE(SUM(distance_km),0), COALESCE(MIN(start_time),''), COALESCE(MAX(end_time),''),
		COALESCE(SUM(clean_point_count),0), COALESCE(SUM(removed_count),0),
		COALESCE(SUM(CASE WHEN distance_km < 0.05 THEN 1 ELSE 0 END),0)
		FROM track_files`).Scan(&s.Files, &s.Points, &s.Vehicles, &s.Distance, &s.StartTime, &s.EndTime,
		&s.CleanPoints, &s.Removed, &s.ZeroFiles)
	return s
}

// TrackCustomers 按客户（车型）分组统计
func TrackCustomers() []map[string]interface{} {
	rows, err := q().Query(`SELECT COALESCE(customer,'未分类'), COUNT(*), COALESCE(SUM(point_count),0),
		COALESCE(SUM(distance_km),0) FROM track_files GROUP BY customer ORDER BY COUNT(*) DESC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []map[string]interface{}
	for rows.Next() {
		var name string
		var files, points int
		var dist float64
		if err := rows.Scan(&name, &files, &points, &dist); err != nil {
			continue
		}
		out = append(out, map[string]interface{}{"name": name, "files": files, "points": points, "distance": dist})
	}
	return out
}

// DayBucket 按天统计轨迹点数（用于概览柱状图）
type DayBucket struct {
	Day    string
	Points int
}

// TrackDaily 按天聚合轨迹点数量
func TrackDaily(fileID int64) []DayBucket {
	query := `SELECT substr(device_time,1,10) AS d, COUNT(*)
		FROM track_points
		WHERE COALESCE(device_time,'')<>''`
	args := []interface{}{}
	if fileID > 0 {
		query += ` AND file_id=?`
		args = append(args, fileID)
	}
	query += ` GROUP BY d ORDER BY d`
	rows, err := q().Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []DayBucket
	for rows.Next() {
		var b DayBucket
		if err := rows.Scan(&b.Day, &b.Points); err != nil {
			continue
		}
		out = append(out, b)
	}
	return out
}

// TrackPlateGroups 按车牌聚合（一个车牌可能有多份文件）
func TrackPlateGroups() []map[string]interface{} {
	rows, err := q().Query(`SELECT plate, COALESCE(MAX(customer),''), COUNT(*), COALESCE(SUM(point_count),0),
		COALESCE(SUM(distance_km),0), COALESCE(MIN(start_time),''), COALESCE(MAX(end_time),''), COALESCE(MAX(max_speed),0)
		FROM track_files GROUP BY plate ORDER BY plate`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []map[string]interface{}
	for rows.Next() {
		var plate, customer, start, end string
		var files, points, maxSpeed int
		var dist float64
		if err := rows.Scan(&plate, &customer, &files, &points, &dist, &start, &end, &maxSpeed); err != nil {
			continue
		}
		out = append(out, map[string]interface{}{
			"plate": plate, "customer": customer, "files": files, "points": points,
			"distance": dist, "start": start, "end": end, "maxSpeed": maxSpeed,
		})
	}
	return out
}

// SortTrackFilesByPlate 按车牌排序（供页面展示）
func SortTrackFilesByPlate(files []TrackFile) {
	sort.Slice(files, func(i, j int) bool {
		if files[i].Plate == files[j].Plate {
			return files[i].ID < files[j].ID
		}
		return files[i].Plate < files[j].Plate
	})
}

// TrackFileGroup 轨迹文件按所属客户（车型）分组
type TrackFileGroup struct {
	Customer string
	Files    []TrackFile
	Vehicles int
	Points   int
	Distance float64
}

// GroupTrackFiles 把轨迹文件按车型分组：组内按车牌排序，组间按车辆数从多到少排序
func GroupTrackFiles(files []TrackFile) []TrackFileGroup {
	idx := map[string]int{}
	var groups []TrackFileGroup
	for _, f := range files {
		name := strings.TrimSpace(f.Customer)
		if name == "" {
			name = "未分类"
		}
		gi, ok := idx[name]
		if !ok {
			gi = len(groups)
			idx[name] = gi
			groups = append(groups, TrackFileGroup{Customer: name})
		}
		g := &groups[gi]
		g.Files = append(g.Files, f)
		g.Points += f.CleanPointCount
		g.Distance += f.DistanceKm
	}
	for i := range groups {
		g := &groups[i]
		sort.SliceStable(g.Files, func(a, b int) bool {
			if g.Files[a].Plate != g.Files[b].Plate {
				return g.Files[a].Plate < g.Files[b].Plate
			}
			return g.Files[a].ID < g.Files[b].ID
		})
		plates := map[string]bool{}
		for _, f := range g.Files {
			key := f.Plate
			if key == "" {
				key = f.SourceName
			}
			plates[key] = true
		}
		g.Vehicles = len(plates)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if len(groups[i].Files) != len(groups[j].Files) {
			return len(groups[i].Files) > len(groups[j].Files)
		}
		return groups[i].Customer < groups[j].Customer
	})
	return groups
}

// FormatTrackRange 时间范围友好显示
func FormatTrackRange(start, end string) string {
	s := shortTrackTime(start)
	e := shortTrackTime(end)
	switch {
	case s == "" && e == "":
		return "—"
	case s == e:
		return s
	case e == "":
		return s
	case s == "":
		return e
	default:
		return s + " ~ " + e
	}
}

func shortTrackTime(s string) string {
	if len(s) >= 16 {
		return strings.Replace(s[:16], "-", "/", -1)
	}
	return s
}

// TrackExportRows 导出用的行数据（保持与导入模板一致的列顺序）
type TrackExportRow struct {
	Seq        int
	Plate      string
	Customer   string
	ServerTime string
	DeviceTime string
	Status     string
	DeviceCode string
	CardNo     string
	Speed      int
	Direction  string
	Odometer   float64
	Address    string
	Note       string
	Lng        float64
	Lat        float64
	State      string
	Alarm      string
}

var trackExportHeaders = []string{
	"序号", "车牌号码", "所属客户", "服务器时间", "设备时间", "车辆状态", "设备编码", "流量卡号",
	"速度(km/h)", "方向", "总里程(km)", "温度1", "温度2", "温度3", "温度4",
	"湿度1", "湿度2", "湿度3", "湿度4", "油量1", "油量2", "位置", "备注", "经度", "纬度", "状态", "报警",
}

// TrackExportHeaders 导出表头
func TrackExportHeaders() []string { return trackExportHeaders }

// BuildExportRows 把轨迹点转成导出行
func BuildExportRows(points []TrackPoint, file TrackFile) []TrackExportRow {
	out := make([]TrackExportRow, 0, len(points))
	for i, p := range points {
		seq := p.Seq
		if seq == 0 {
			seq = i + 1
		}
		out = append(out, TrackExportRow{
			Seq: seq, Plate: p.Plate, Customer: file.Customer,
			ServerTime: p.ServerTime, DeviceTime: p.DeviceTime,
			Status: "正常", DeviceCode: file.DeviceCode, CardNo: "",
			Speed: p.Speed, Direction: p.Direction, Odometer: p.Odometer,
			Address: p.Address, Note: "", Lng: p.Lng, Lat: p.Lat,
			State: p.Status, Alarm: p.Alarm,
		})
	}
	return out
}

// PlateShort 取车牌用于头像的缩写：去掉省市简称后取前两位，如 京AAD2160 → AD
func PlateShort(plate string) string {
	r := []rune(plate)
	if len(r) >= 3 {
		return string(r[1:3])
	}
	if len(r) > 0 {
		return string(r)
	}
	return "轨"
}

var _ = fmt.Sprintf
