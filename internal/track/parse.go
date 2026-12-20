package track

import (
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shakinm/xlsReader/xls"
	"github.com/xuri/excelize/v2"
)

// Point 单个轨迹点（对应导出表格的一行）
type Point struct {
	Seq        int
	Plate      string
	Customer   string
	ServerTime time.Time
	DeviceTime time.Time
	Speed      int
	Direction  string
	Odometer   float64
	Lng        float64
	Lat        float64
	Address    string
	Status     string
	Alarm      string
}

// File 一个轨迹文件的解析结果
type File struct {
	Plate      string
	Customer   string
	DeviceCode string
	SourceName string
	Points     []Point
}

// 表头列名（与导出模板一致，按位置解析以兼容列顺序差异）
var headerAliases = map[string][]string{
	"seq":        {"序号"},
	"plate":      {"车牌号码", "车牌"},
	"customer":   {"所属客户"},
	"serverTime": {"服务器时间"},
	"deviceTime": {"设备时间"},
	"deviceCode": {"设备编码"},
	"speed":      {"速度(km/h)", "速度（km/h）", "速度"},
	"direction":  {"方向"},
	"odometer":   {"总里程(km)", "总里程（km）", "总里程"},
	"address":    {"位置"},
	"lng":        {"经度"},
	"lat":        {"纬度"},
	"status":     {"状态"},
	"alarm":      {"报警"},
}

// excelEpoch Excel 日期序列号基准（1899-12-30，兼容 1900 闰年缺陷）
var excelEpoch = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)

// ParseFile 根据文件魔数自动选择解析器。
// 实测数据中部分 .xlsx 扩展名的文件实际是 OLE2 旧版 xls，需按魔数判断。
func ParseFile(path string) (*File, error) {
	isXLS, err := isOLE2(path)
	if err != nil {
		return nil, err
	}
	if isXLS {
		return parseXLS(path)
	}
	return parseXLSX(path)
}

// isOLE2 检测文件是否为 OLE2 复合文档（旧版 .xls）
func isOLE2(path string) (bool, error) {
	f, err := openFile(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var magic [8]byte
	if _, err := f.Read(magic[:]); err != nil {
		return false, fmt.Errorf("read magic: %w", err)
	}
	return magic[0] == 0xD0 && magic[1] == 0xCF && magic[2] == 0x11 && magic[3] == 0xE0, nil
}

// parseXLSX 解析 xlsx（excelize）
func parseXLSX(path string) (*File, error) {
	f, err := excelize.OpenFile(path)
	if err != nil {
		return nil, fmt.Errorf("open xlsx: %w", err)
	}
	defer f.Close()

	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, fmt.Errorf("no sheet in %s", filepath.Base(path))
	}
	sheet := sheets[0]
	rows, err := f.Rows(sheet)
	if err != nil {
		return nil, fmt.Errorf("read rows: %w", err)
	}
	defer rows.Close()

	out := &File{SourceName: filepath.Base(path)}
	col := map[string]int{}
	headerSeen := false
	rowNum := 0

	for rows.Next() {
		rowNum++
		rec, err := rows.Columns()
		if err != nil {
			continue
		}
		if !headerSeen {
			col = mapHeader(rec)
			if len(col) == 0 {
				continue // 跳过标题前的空行/说明行
			}
			headerSeen = true
			continue
		}
		// 日期列取原始序列号：excelize 默认会把日期单元格格式化成
		// "1/1/26 00:09" 这类两位年份文本，容易解析失败
		for _, field := range []string{"serverTime", "deviceTime"} {
			idx, ok := col[field]
			if !ok || idx >= len(rec) {
				continue
			}
			cn, err := excelize.CoordinatesToCellName(idx+1, rowNum)
			if err != nil {
				continue
			}
			if raw, err := f.GetCellValue(sheet, cn, excelize.Options{RawCellValue: true}); err == nil && raw != "" {
				rec[idx] = raw
			}
		}
		p, ok := buildPoint(rec, col)
		if !ok {
			continue
		}
		out.Points = append(out.Points, p)
	}
	if err := rows.Error(); err != nil {
		return nil, err
	}
	return finalize(out)
}

// parseXLS 解析旧版 xls（shakinm/xlsReader）
func parseXLS(path string) (*File, error) {
	wb, err := xls.OpenFile(path)
	if err != nil {
		return nil, fmt.Errorf("open xls: %w", err)
	}
	sheet, err := wb.GetSheet(0)
	if err != nil {
		return nil, fmt.Errorf("get sheet: %w", err)
	}

	out := &File{SourceName: filepath.Base(path)}
	col := map[string]int{}
	headerSeen := false

	total := sheet.GetNumberRows()
	for r := 0; r < total; r++ {
		row, err := sheet.GetRow(r)
		if err != nil || row == nil {
			continue
		}
		raw := row.GetCols()
		rec := make([]string, len(raw))
		for i, c := range raw {
			if c == nil {
				continue
			}
			rec[i] = c.GetString()
		}
		if !headerSeen {
			col = mapHeader(rec)
			if len(col) == 0 {
				continue
			}
			headerSeen = true
			continue
		}
		p, ok := buildPoint(rec, col)
		if !ok {
			continue
		}
		out.Points = append(out.Points, p)
	}
	return finalize(out)
}

// mapHeader 把表头行映射成 字段名 -> 列下标
func mapHeader(cells []string) map[string]int {
	col := map[string]int{}
	for i, raw := range cells {
		name := strings.TrimSpace(strings.ReplaceAll(raw, " ", ""))
		if name == "" {
			continue
		}
		for field, aliases := range headerAliases {
			for _, a := range aliases {
				if name == a {
					col[field] = i
					break
				}
			}
		}
	}
	// 至少要能定位经纬度，否则不是轨迹表
	if _, ok := col["lng"]; !ok {
		return nil
	}
	if _, ok := col["lat"]; !ok {
		return nil
	}
	return col
}

// buildPoint 从一行单元格构造轨迹点
func buildPoint(cells []string, col map[string]int) (Point, bool) {
	get := func(field string) string {
		i, ok := col[field]
		if !ok || i >= len(cells) {
			return ""
		}
		return strings.TrimSpace(cells[i])
	}

	lng, errL := strconv.ParseFloat(get("lng"), 64)
	lat, errA := strconv.ParseFloat(get("lat"), 64)
	if errL != nil || errA != nil {
		return Point{}, false
	}
	// 过滤无效坐标（0,0 或超出中国范围）
	if lng == 0 || lat == 0 || math.Abs(lng) > 180 || math.Abs(lat) > 90 {
		return Point{}, false
	}

	p := Point{
		Plate:     get("plate"),
		Customer:  get("customer"),
		Direction: get("direction"),
		Address:   get("address"),
		Status:    get("status"),
		Alarm:     get("alarm"),
		Lng:       lng,
		Lat:       lat,
	}
	if v, err := strconv.Atoi(get("seq")); err == nil {
		p.Seq = v
	}
	if v, err := strconv.ParseFloat(get("speed"), 64); err == nil {
		p.Speed = int(math.Round(v))
	}
	if v, err := strconv.ParseFloat(get("odometer"), 64); err == nil {
		p.Odometer = v
	}
	p.ServerTime = parseTime(get("serverTime"))
	p.DeviceTime = parseTime(get("deviceTime"))
	return p, true
}

// parseTime 兼容 Excel 序列号与多种常见文本时间格式
func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	// Excel 序列号，如 46028.451157407406
	if f, err := strconv.ParseFloat(s, 64); err == nil && f > 20000 && f < 90000 {
		return excelEpoch.Add(time.Duration(f * 24 * float64(time.Hour)))
	}
	layouts := []string{
		"2006-01-02 15:04:05",
		"2006/01/02 15:04:05",
		"2006-01-02 15:04",
		"2006/01/02 15:04",
		"2006-01-02T15:04:05",
		"2006-01-02",
		// excelize 格式化后的两位年份文本，如 "1/1/26 00:09"
		"1/2/06 15:04:05",
		"1/2/06 15:04",
	}
	for _, l := range layouts {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}

// finalize 排序、填充文件级元数据
func finalize(f *File) (*File, error) {
	if len(f.Points) == 0 {
		return nil, fmt.Errorf("no valid track point in %s", f.SourceName)
	}
	// 按设备时间排序（设备时间为空的保持相对顺序排在最后）
	stableSortPoints(f.Points)

	first := f.Points[0]
	if f.Plate == "" {
		f.Plate = first.Plate
	}
	if f.Plate == "" {
		// 退回到文件名（去掉扩展名）
		f.Plate = strings.TrimSuffix(f.SourceName, filepath.Ext(f.SourceName))
	}
	if f.Customer == "" {
		f.Customer = first.Customer
	}
	return f, nil
}

// effectiveTime 轨迹点的有效时间：只使用设备时间 device_time，不再回退服务器时间。
// 设备时间为空/无法解析的点由清洗环节标记为"时间为空"异常。
func effectiveTime(p Point) time.Time {
	return p.DeviceTime
}

// stableSortPoints 按设备时间升序排序，时间为空排在最后，时间相同的保持原顺序
func stableSortPoints(pts []Point) {
	sort.SliceStable(pts, func(i, j int) bool {
		a, b := pts[i].DeviceTime, pts[j].DeviceTime
		if a.IsZero() {
			return false
		}
		if b.IsZero() {
			return true
		}
		return a.Before(b)
	})
}

// Stats 轨迹文件统计信息
type Stats struct {
	PointCount int
	Start      time.Time
	End        time.Time
	DistanceKm float64
	MaxSpeed   int
}

// Summarize 计算点数、时间跨度、里程与最高速度。
// 里程为 GPS 相邻有效点球面距离累加，并跳过两类无效位移：
//  1. 相邻点间隔超过 cleanGapS（时间缺口，离线/隧道后重连）；
//  2. 两端速度均为 0 且里程表读数不变（静止时定位坐标抖动）。
func Summarize(f *File) Stats {
	st := Stats{PointCount: len(f.Points)}
	var prevTime time.Time
	hasPrev := false
	var prev Point
	for _, p := range f.Points {
		t := effectiveTime(p)
		if t.IsZero() {
			continue
		}
		if st.Start.IsZero() || t.Before(st.Start) {
			st.Start = t
		}
		if st.End.IsZero() || t.After(st.End) {
			st.End = t
		}
		if p.Speed > st.MaxSpeed {
			st.MaxSpeed = p.Speed
		}
		if hasPrev {
			dt := t.Sub(prevTime).Seconds()
			if dt <= cleanGapS {
				// 静止抖动：速度均为 0 且里程表未变化，坐标位移视为定位噪声，不计里程
				stationary := prev.Speed == 0 && p.Speed == 0 && prev.Odometer == p.Odometer
				if !stationary {
					d := HaversineKm(prev.Lat, prev.Lng, p.Lat, p.Lng)
					// 忽略定位漂移造成的异常跳变
					if d < 5 {
						st.DistanceKm += d
					}
				}
			}
		}
		prev, prevTime, hasPrev = p, t, true
	}
	return st
}

// HaversineKm 两点间球面距离（公里）
func HaversineKm(lat1, lng1, lat2, lng2 float64) float64 {
	const R = 6371.0
	dLat := (lat2 - lat1) * math.Pi / 180
	dLng := (lng2 - lng1) * math.Pi / 180
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180)*math.Cos(lat2*math.Pi/180)*
			math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * R * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}
