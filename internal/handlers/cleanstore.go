package handlers

import (
	"database/sql"
	"log"
	"time"

	"haul/internal/track"
)

// trackRow 原始轨迹行的公共表示（导入与回填共用）
type trackRow struct {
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

func rowFromTrackPoint(p TrackPoint) trackRow {
	return trackRow{
		Seq: p.Seq, Plate: p.Plate, ServerTime: p.ServerTime, DeviceTime: p.DeviceTime,
		Speed: p.Speed, Direction: p.Direction, Odometer: p.Odometer,
		Lng: p.Lng, Lat: p.Lat, Address: p.Address, Status: p.Status, Alarm: p.Alarm,
	}
}

func rowFromFilePoint(p track.Point) trackRow {
	st, dt := "", ""
	if !p.ServerTime.IsZero() {
		st = p.ServerTime.Format(trackTimeLayout)
	}
	if !p.DeviceTime.IsZero() {
		dt = p.DeviceTime.Format(trackTimeLayout)
	}
	return trackRow{
		Seq: p.Seq, Plate: p.Plate, ServerTime: st, DeviceTime: dt,
		Speed: p.Speed, Direction: p.Direction, Odometer: p.Odometer,
		Lng: p.Lng, Lat: p.Lat, Address: p.Address, Status: p.Status, Alarm: p.Alarm,
	}
}

// effectiveTimeStr 轨迹展示使用的时间：只取设备时间 device_time，缺失时为空，不再回退服务器时间。
// 源数据中 server_time 存在乱序、重复、回跳等异常，统一以设备时间作为清洗与展示的时间基准。
func effectiveTimeStr(serverTime, deviceTime string) string {
	return deviceTime
}

// effectiveTime 把设备时间解析为 time.Time；为空或格式非法时返回零值
func effectiveTime(serverTime, deviceTime string) time.Time {
	s := effectiveTimeStr(serverTime, deviceTime)
	if s == "" {
		return time.Time{}
	}
	if v, err := time.ParseInLocation(trackTimeLayout, s, time.Local); err == nil {
		return v
	}
	return time.Time{}
}

// cleanInput 把行数据转换为清洗算法输入（只使用设备时间，缺失时为零值，由算法标记为时间为空）
func cleanInput(rows []trackRow) []track.CleanPoint {
	out := make([]track.CleanPoint, len(rows))
	for i, r := range rows {
		out[i] = track.CleanPoint{
			Lng: r.Lng, Lat: r.Lat, Speed: r.Speed, Odometer: r.Odometer,
			Time: effectiveTime(r.ServerTime, r.DeviceTime),
		}
	}
	return out
}

// rawGPSDistanceKm 从原始轨迹行按当前统计算法重算 GPS 累计里程（时间缺口切段、跳过静止抖动）
func rawGPSDistanceKm(rows []trackRow) float64 {
	pts := make([]track.Point, len(rows))
	for i, r := range rows {
		pts[i] = track.Point{
			Lat: r.Lat, Lng: r.Lng, Speed: r.Speed, Odometer: r.Odometer,
			DeviceTime: effectiveTime(r.ServerTime, r.DeviceTime),
		}
	}
	return track.Summarize(&track.File{Points: pts}).DistanceKm
}

// insertCleanedRows 写入清洗后轨迹点、被剔除异常点，并更新文件级清洗统计。
// 需在调用方事务内执行。
func insertCleanedRows(tx *sql.Tx, fileID int64, rows []trackRow, rawIDs []int64, cr track.CleanResult, cleanedAt string) error {
	cleanStmt, err := tx.Prepare(`INSERT INTO track_points_clean
		(file_id, raw_id, raw_seq, seq, plate, server_time, device_time, speed, direction, odometer, lng, lat, address, status, alarm)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer cleanStmt.Close()

	for _, idx := range cr.KeptIndices {
		r := rows[idx]
		if _, err := cleanStmt.Exec(fileID, rawIDs[idx], idx, r.Seq, r.Plate, r.ServerTime, r.DeviceTime,
			r.Speed, r.Direction, r.Odometer, r.Lng, r.Lat, r.Address, r.Status, r.Alarm); err != nil {
			return err
		}
	}

	rmStmt, err := tx.Prepare(`INSERT INTO track_removed_points
		(file_id, raw_id, raw_seq, plate, server_time, device_time, speed, direction, odometer, lng, lat, address,
		 reason, anchor_raw_seq, anchor_lng, anchor_lat, deviation_m)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer rmStmt.Close()

	for _, rm := range cr.Removed {
		if rm.Index < 0 || rm.Index >= len(rows) {
			continue
		}
		r := rows[rm.Index]
		anchorLng, anchorLat := r.Lng, r.Lat
		if rm.AnchorIndex >= 0 && rm.AnchorIndex < len(rows) {
			anchorLng = rows[rm.AnchorIndex].Lng
			anchorLat = rows[rm.AnchorIndex].Lat
		}
		if _, err := rmStmt.Exec(fileID, rawIDs[rm.Index], rm.Index, r.Plate, r.ServerTime, r.DeviceTime,
			r.Speed, r.Direction, r.Odometer, r.Lng, r.Lat, r.Address,
			rm.Reason, rm.AnchorIndex, anchorLng, anchorLat, rm.DistanceM); err != nil {
			return err
		}
	}

	_, err = tx.Exec(`UPDATE track_files SET clean_point_count=?, removed_count=?, cleaned_at=?, clean_version=? WHERE id=?`,
		len(cr.KeptIndices), len(cr.Removed), cleanedAt, track.CleanVersion, fileID)
	return err
}

// TrackCleanPoints 读取指定文件的清洗后轨迹点（按原始顺序）
func TrackCleanPoints(fileID int64) ([]TrackPoint, error) {
	rows, err := q().Query(`SELECT id, file_id, COALESCE(seq,0), plate, COALESCE(server_time,''), COALESCE(device_time,''),
		COALESCE(speed,0), COALESCE(direction,''), COALESCE(odometer,0), lng, lat,
		COALESCE(address,''), COALESCE(status,''), COALESCE(alarm,'')
		FROM track_points_clean WHERE file_id=? ORDER BY raw_seq, id`, fileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrackPoint
	for rows.Next() {
		var p TrackPoint
		if err := rows.Scan(&p.ID, &p.FileID, &p.Seq, &p.Plate, &p.ServerTime, &p.DeviceTime,
			&p.Speed, &p.Direction, &p.Odometer, &p.Lng, &p.Lat, &p.Address, &p.Status, &p.Alarm); err != nil {
			log.Printf("TrackCleanPoints scan: %v", err)
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// TrackCleanSeqs 清洗后轨迹点在原始序列中的下标（升序）
func TrackCleanSeqs(fileID int64) ([]int, error) {
	rows, err := q().Query(`SELECT raw_seq FROM track_points_clean WHERE file_id=? ORDER BY raw_seq, id`, fileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var seq int
		if err := rows.Scan(&seq); err != nil {
			return nil, err
		}
		out = append(out, seq)
	}
	return out, rows.Err()
}

// TrackRemovedPoint 被剔除的异常点
type TrackRemovedPoint struct {
	ID         int64
	FileID     int64
	RawID      int64
	RawSeq     int
	Plate      string
	ServerTime string
	DeviceTime string
	Speed      int
	Direction  string
	Odometer   float64
	Lng        float64
	Lat        float64
	Address    string
	Reason     string
	AnchorSeq  int
	AnchorLng  float64
	AnchorLat  float64
	DeviationM float64
}

// Time 异常点展示/分组使用的时间（设备时间，缺失时为空）
func (p TrackRemovedPoint) Time() string {
	return effectiveTimeStr(p.ServerTime, p.DeviceTime)
}

// TrackRemovedPoints 读取指定文件被剔除的异常点（按原始顺序）
func TrackRemovedPoints(fileID int64) ([]TrackRemovedPoint, error) {
	rows, err := q().Query(`SELECT id, file_id, COALESCE(raw_id,0), COALESCE(raw_seq,0), COALESCE(plate,''),
		COALESCE(server_time,''), COALESCE(device_time,''), COALESCE(speed,0), COALESCE(direction,''), COALESCE(odometer,0),
		lng, lat, COALESCE(address,''), COALESCE(reason,''), COALESCE(anchor_raw_seq,0),
		COALESCE(anchor_lng,0), COALESCE(anchor_lat,0), COALESCE(deviation_m,0)
		FROM track_removed_points WHERE file_id=? ORDER BY raw_seq, id`, fileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrackRemovedPoint
	for rows.Next() {
		var p TrackRemovedPoint
		if err := rows.Scan(&p.ID, &p.FileID, &p.RawID, &p.RawSeq, &p.Plate, &p.ServerTime, &p.DeviceTime,
			&p.Speed, &p.Direction, &p.Odometer, &p.Lng, &p.Lat, &p.Address,
			&p.Reason, &p.AnchorSeq, &p.AnchorLng, &p.AnchorLat, &p.DeviationM); err != nil {
			log.Printf("TrackRemovedPoints scan: %v", err)
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// BackfillTrackCleaning 对尚未按当前算法版本清洗的轨迹文件执行全量清洗。
// 服务启动时调用；已有数据的旧库会在首次启动时自动补全，结果与原始点分开保存。
func BackfillTrackCleaning() (int, error) {
	rows, err := q().Query(`SELECT id, plate, source_name FROM track_files
		WHERE COALESCE(clean_version,0) < ? ORDER BY id`, track.CleanVersion)
	if err != nil {
		return 0, err
	}
	type pendingFile struct {
		id    int64
		plate string
		name  string
	}
	var pending []pendingFile
	for rows.Next() {
		var p pendingFile
		if err := rows.Scan(&p.id, &p.plate, &p.name); err != nil {
			continue
		}
		pending = append(pending, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(pending) == 0 {
		return 0, nil
	}

	start := time.Now()
	done := 0
	for _, pf := range pending {
		pts, err := TrackRawPoints(pf.id)
		if err != nil {
			log.Printf("clean backfill %s(%d): load raw: %v", pf.plate, pf.id, err)
			continue
		}
		rowsData := make([]trackRow, len(pts))
		rawIDs := make([]int64, len(pts))
		for i, p := range pts {
			rowsData[i] = rowFromTrackPoint(p)
			rawIDs[i] = p.ID
		}
		cr := track.Clean(cleanInput(rowsData))

		tx, err := q().Begin()
		if err != nil {
			log.Printf("clean backfill %s(%d): begin: %v", pf.plate, pf.id, err)
			continue
		}
		if _, err := tx.Exec(`DELETE FROM track_points_clean WHERE file_id=?`, pf.id); err != nil {
			_ = tx.Rollback()
			log.Printf("clean backfill %s(%d): clear clean: %v", pf.plate, pf.id, err)
			continue
		}
		if _, err := tx.Exec(`DELETE FROM track_removed_points WHERE file_id=?`, pf.id); err != nil {
			_ = tx.Rollback()
			log.Printf("clean backfill %s(%d): clear removed: %v", pf.plate, pf.id, err)
			continue
		}
		if err := insertCleanedRows(tx, pf.id, rowsData, rawIDs, cr, time.Now().Format(trackTimeLayout)); err != nil {
			_ = tx.Rollback()
			log.Printf("clean backfill %s(%d): write: %v", pf.plate, pf.id, err)
			continue
		}
		// 文件起止时间按设备时间重算（仅统计设备时间非空的点），列表/回放/清洗基准一致
		if _, err := tx.Exec(`UPDATE track_files SET
			start_time=COALESCE((SELECT MIN(device_time) FROM track_points
				WHERE file_id=? AND COALESCE(device_time,'')<>''),''),
			end_time=COALESCE((SELECT MAX(device_time) FROM track_points
				WHERE file_id=? AND COALESCE(device_time,'')<>''),'')
			WHERE id=?`, pf.id, pf.id, pf.id); err != nil {
			_ = tx.Rollback()
			log.Printf("clean backfill %s(%d): refresh time range: %v", pf.plate, pf.id, err)
			continue
		}
		if _, err := tx.Exec(`UPDATE track_files SET distance_km=? WHERE id=?`,
			rawGPSDistanceKm(rowsData), pf.id); err != nil {
			_ = tx.Rollback()
			log.Printf("clean backfill %s(%d): refresh distance: %v", pf.plate, pf.id, err)
			continue
		}
		if err := tx.Commit(); err != nil {
			log.Printf("clean backfill %s(%d): commit: %v", pf.plate, pf.id, err)
			continue
		}
		done++
		if done%5 == 0 || done == len(pending) {
			log.Printf("clean backfill: %d/%d files (%.1fs)", done, len(pending), time.Since(start).Seconds())
		}
	}
	return done, nil
}
