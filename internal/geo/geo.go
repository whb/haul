// Package geo 负责把演示数据里的 SVG 画布坐标映射到高德地图的真实经纬度。
// 画布坐标系：x ∈ [0,1000]，y ∈ [0,700]，y 向下增大。
// 映射区域：北京二环至四环之间约 8km × 8km 的范围（国贸 / 王府井 / 西单一带）。
package geo

const (
	CanvasW = 1000.0
	CanvasH = 700.0

	LngMin  = 116.3500 // x = 0
	LngSpan = 0.1000   // x = 1000
	LatMax  = 39.9400  // y = 0
	LatSpan = 0.0750   // y = 700
)

// ToLng 把画布 x 坐标转换为经度
func ToLng(x float64) float64 { return LngMin + x/CanvasW*LngSpan }

// ToLat 把画布 y 坐标转换为纬度（y 越大纬度越小）
func ToLat(y float64) float64 { return LatMax - y/CanvasH*LatSpan }

// Center 返回画布中心对应的经纬度
func Center() [2]float64 { return [2]float64{ToLng(500), ToLat(350)} }

// Pair 同时转换 x/y
func Pair(x, y float64) [2]float64 { return [2]float64{ToLng(x), ToLat(y)} }
