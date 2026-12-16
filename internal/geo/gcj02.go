package geo

import "math"

// GCJ-02（俗称"火星坐标"）是中国大陆地图服务商使用的加密坐标系。
// GPS 模块直接输出的 WGS-84 坐标若不经转换直接叠加到高德地图，
// 会有数百米的系统性偏移。本文件提供两者之间的转换。

const (
	gcjA  = 6378245.0              // 克拉索夫斯基椭球长半轴
	gcjEE = 0.00669342162296594323 // 椭球偏心率平方
)

// outOfChina 判断坐标是否在中国大陆范围之外。
// 境外坐标不做加密，原样返回。
func outOfChina(lng, lat float64) bool {
	if lng < 72.004 || lng > 137.8347 {
		return true
	}
	if lat < 0.8293 || lat > 55.8271 {
		return true
	}
	return false
}

func transformLat(x, y float64) float64 {
	ret := -100.0 + 2.0*x + 3.0*y + 0.2*y*y + 0.1*x*y + 0.2*math.Sqrt(math.Abs(x))
	ret += (20.0*math.Sin(6.0*x*math.Pi) + 20.0*math.Sin(2.0*x*math.Pi)) * 2.0 / 3.0
	ret += (20.0*math.Sin(y*math.Pi) + 40.0*math.Sin(y/3.0*math.Pi)) * 2.0 / 3.0
	ret += (160.0*math.Sin(y/12.0*math.Pi) + 320*math.Sin(y*math.Pi/30.0)) * 2.0 / 3.0
	return ret
}

func transformLng(x, y float64) float64 {
	ret := 300.0 + x + 2.0*y + 0.1*x*x + 0.1*x*y + 0.1*math.Sqrt(math.Abs(x))
	ret += (20.0*math.Sin(6.0*x*math.Pi) + 20.0*math.Sin(2.0*x*math.Pi)) * 2.0 / 3.0
	ret += (20.0*math.Sin(x*math.Pi) + 40.0*math.Sin(x/3.0*math.Pi)) * 2.0 / 3.0
	ret += (150.0*math.Sin(x/12.0*math.Pi) + 300.0*math.Sin(x/30.0*math.Pi)) * 2.0 / 3.0
	return ret
}

// WGS84ToGCJ02 把 GPS 原始坐标（WGS-84）转换为高德地图使用的 GCJ-02。
// 返回值顺序与输入一致：经度、纬度。
func WGS84ToGCJ02(lng, lat float64) (float64, float64) {
	if outOfChina(lng, lat) {
		return lng, lat
	}

	dLat := transformLat(lng-105.0, lat-35.0)
	dLng := transformLng(lng-105.0, lat-35.0)

	radLat := lat / 180.0 * math.Pi
	magic := math.Sin(radLat)
	magic = 1 - gcjEE*magic*magic
	sqrtMagic := math.Sqrt(magic)

	dLat = (dLat * 180.0) / ((gcjA * (1 - gcjEE)) / (magic * sqrtMagic) * math.Pi)
	dLng = (dLng * 180.0) / (gcjA / sqrtMagic * math.Cos(radLat) * math.Pi)

	return lng + dLng, lat + dLat
}

// GCJ02ToWGS84 把高德坐标（GCJ-02）反算回 GPS 原始坐标（WGS-84）。
// 正向转换没有解析逆函数，采用迭代逼近，通常 3 次即可达到亚米级精度。
func GCJ02ToWGS84(lng, lat float64) (float64, float64) {
	if outOfChina(lng, lat) {
		return lng, lat
	}

	wlng, wlat := lng, lat
	for i := 0; i < 5; i++ {
		clng, clat := WGS84ToGCJ02(wlng, wlat)
		wlng -= clng - lng
		wlat -= clat - lat
	}
	return wlng, wlat
}
