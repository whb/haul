package geo

import (
	"math"
	"testing"
)

// meters 粗略换算两点间的平面距离（米）
func meters(dLng, dLat float64) float64 {
	return math.Sqrt(math.Pow(dLng*111320*math.Cos(35*math.Pi/180), 2) + math.Pow(dLat*110540, 2))
}

// 已核实的公开对照点：WGS-84 天安门 → GCJ-02（多在线转换服务交叉验证一致）
func TestWGS84ToGCJ02KnownPoint(t *testing.T) {
	gotLng, gotLat := WGS84ToGCJ02(116.397428, 39.909230)
	errM := meters(gotLng-116.403672, gotLat-39.910634)
	t.Logf("北京天安门: got=(%.6f, %.6f) 误差=%.2fm", gotLng, gotLat, errM)
	if errM > 2 {
		t.Errorf("转换误差过大: %.2fm", errM)
	}
}

// 往返一致性是算法正确性的可靠判据：覆盖多个城市，不依赖外部真值
func TestRoundTrip(t *testing.T) {
	points := [][2]float64{
		{116.568652, 39.756737}, // 北京通州（实际轨迹数据）
		{121.473701, 31.230416}, // 上海
		{113.264385, 23.129112}, // 广州
		{104.066200, 30.657300}, // 成都
		{116.397428, 39.909230}, // 北京
	}
	for _, p := range points {
		gLng, gLat := WGS84ToGCJ02(p[0], p[1])
		wLng, wLat := GCJ02ToWGS84(gLng, gLat)
		errM := meters(wLng-p[0], wLat-p[1])
		t.Logf("(%.6f,%.6f) -> GCJ(%.6f,%.6f) -> 回转误差 %.3fm", p[0], p[1], gLng, gLat, errM)
		if errM > 1 {
			t.Errorf("往返误差过大: %.3fm", errM)
		}
	}
}

// 境外坐标不做加密，原样返回
func TestOutOfChina(t *testing.T) {
	lng, lat := WGS84ToGCJ02(139.691706, 35.689487) // 东京
	if lng != 139.691706 || lat != 35.689487 {
		t.Errorf("境外坐标不应转换: got=(%f,%f)", lng, lat)
	}
}
