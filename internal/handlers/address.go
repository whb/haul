package handlers

import (
	"regexp"
	"strings"
	"unicode"
)

// 地址行政区划解析（轨迹起终点展示用）：
// 起终点地址完整形式很长（省 市 区县 乡镇 道路 门牌 参照物），顶栏只展示到区/镇级别。
var (
	reMuni     = regexp.MustCompile(`^(?:北京|天津|上海|重庆)市?`)
	reProvince = regexp.MustCompile(`^[\p{Han}]{2,12}?(?:省|自治区|特别行政区)`)
	rePrefect  = regexp.MustCompile(`^[\p{Han}]{2,14}?(?:自治州|地区|市|盟)`)
	reCounty   = regexp.MustCompile(`^[\p{Han}]{2,16}?(?:自治县|自治旗|区|县|旗|市)`)
	reTown     = regexp.MustCompile(`^[\p{Han}]{2,12}?(?:街道|民族乡|民族镇|镇|乡|苏木)`)
)

// shortAutonomous 自治县/自治旗/自治州用常见简称：去掉民族名称，只保留地名+县/旗/州
// 例如：元江哈尼族彝族傣族自治县 -> 元江县；楚雄彝族自治州 -> 楚雄州
var reEthnicSuffix = regexp.MustCompile(`(?:(?:维吾尔|柯尔克孜|乌孜别克|俄罗斯|鄂温克|鄂伦春|塔吉克|塔塔尔|哈萨克|达斡尔|撒拉|土家|哈尼|傈僳|拉祜|景颇|布朗|阿昌|普米|德昂|保安|裕固|独龙|赫哲|门巴|珞巴|基诺|仫佬|仡佬|毛南|锡伯|纳西|东乡|布依|朝鲜|蒙古|苗|彝|壮|满|侗|瑶|白|傣|黎|佤|畲|高山|水|羌|回|藏|怒|京|土)族)+自治([县旗州])$`)

func shortAutonomous(name string) string {
	loc := reEthnicSuffix.FindStringIndex(name)
	if loc == nil || loc[0] == 0 {
		return name
	}
	var unit string
	switch {
	case strings.HasSuffix(name, "自治县"):
		unit = "县"
	case strings.HasSuffix(name, "自治旗"):
		unit = "旗"
	case strings.HasSuffix(name, "自治州"):
		unit = "州"
	default:
		return name
	}
	return name[:loc[0]] + unit
}

// shortAddress 把完整地址缩写为区/镇级别，例如：
//   - 河南省 许昌市 长葛市 佛耳湖镇 京港澳高速公路… -> 长葛市佛耳湖镇
//   - 北京市 通州区 马驹桥镇 兴贸南街…           -> 通州区马驹桥镇
//   - 北京市 昌平区 史各庄街道 永旺西街…         -> 昌平区史各庄
//   - 山东省 枣庄市 薛城区 兴仁街道 …            -> 枣庄市薛城区
//
// 规则：
//   - 直辖市：区/县 + 镇/乡/街道（街道去掉「街道」二字）
//   - 省/自治区：县级市/县/旗 + 镇/乡/街道；区 + 镇/乡 取「区+镇」，区 + 街道（或无乡镇）
//     取「地级市+区」
//   - 解析失败时回退为原地址（由界面省略显示）
func shortAddress(addr string) string {
	raw := strings.TrimSpace(addr)
	if raw == "" {
		return ""
	}
	rest := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, raw)

	municipality := false
	if m := reMuni.FindString(rest); m != "" {
		municipality = true
		rest = rest[len(m):]
	} else if m := reProvince.FindString(rest); m != "" {
		rest = rest[len(m):]
	}

	prefecture, county := "", ""
	if municipality {
		if m := reCounty.FindString(rest); m != "" {
			county = m
			rest = rest[len(m):]
		}
	} else {
		if m := rePrefect.FindString(rest); m != "" {
			prefecture = m
			rest = rest[len(m):]
		}
		if m := reCounty.FindString(rest); m != "" {
			county = m
			rest = rest[len(m):]
		} else if prefecture != "" && reTown.MatchString(rest) {
			// 省直辖县级市（如 河南省 济源市 沁园街道）：前面的「市」就是县级市
			county = prefecture
			prefecture = ""
		}
	}

	town := ""
	if m := reTown.FindString(rest); m != "" {
		town = m
	}

	if county == "" {
		return raw
	}
	county = shortAutonomous(county)

	shortTown := func(t string) string {
		return strings.TrimSuffix(t, "街道")
	}

	if municipality {
		if town == "" {
			return county
		}
		return county + shortTown(town)
	}

	// 省/自治区
	if strings.HasSuffix(county, "区") {
		if town != "" && (strings.HasSuffix(town, "镇") || strings.HasSuffix(town, "乡") || strings.HasSuffix(town, "苏木")) {
			return county + town
		}
		if prefecture != "" {
			return prefecture + county
		}
		return county
	}
	if town == "" {
		return county
	}
	return county + shortTown(town)
}
