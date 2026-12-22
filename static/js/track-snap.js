/**
 * 车辆轨迹 · 道路吸附（高德轨迹纠偏 AMap.GraspRoad）
 *
 * 背景：GPS 点本身基本落在道路上，但采样间隔内车辆转弯时，
 * 两点直连会切弯、穿楼，明显偏离道路。本模块把整段轨迹送入
 * 高德轨迹纠偏服务，得到贴合路网的路径。
 *
 * 关键点：
 * - GraspRoad 单次最多 500 点，这里按 480 点分块，失败块自动降级为原始直线；
 * - 纠偏返回点数与输入点数不一致，需把「原始点」映射到「纠偏路径」的索引，
 *   回放时按映射索引截取已驶过轨迹、定位车辆图标；
 * - 坐标必须是 GCJ-02（由 /api/track-data 输出），时间首点为 unix 秒、其余为相对秒。
 */
(function (global) {
  'use strict';

  var CHUNK_SIZE = 480;                 // 高德限制 500，留余量
  var DIR_DEG = {
    '北': 0, '东北': 45, '东': 90, '东南': 135,
    '南': 180, '西南': 225, '西': 270, '西北': 315
  };

  var grasp = null;
  var pluginBroken = false;

  // 高德 JS API 的插件按需动态加载；加载一次后复用实例
  function ensurePlugin(cb) {
    if (typeof global.AMap === 'undefined') {
      cb(new Error('地图组件未加载'));
      return;
    }
    if (grasp) { cb(null, grasp); return; }
    if (pluginBroken) { cb(new Error('轨迹纠偏插件不可用')); return; }
    try {
      global.AMap.plugin('AMap.GraspRoad', function () {
        try {
          grasp = new global.AMap.GraspRoad();
          cb(null, grasp);
        } catch (e) {
          pluginBroken = true;
          cb(e);
        }
      });
    } catch (e) {
      pluginBroken = true;
      cb(e);
    }
  }

  // "2026-01-04 07:46:04" -> unix 秒（替换横杠以兼容各浏览器）
  function toUnix(t) {
    if (!t) return 0;
    var m = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2}):(\d{2})/.exec(t);
    var ms;
    if (m) {
      ms = new Date(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6]).getTime();
    } else {
      ms = Date.parse(String(t).replace(/-/g, '/'));
    }
    return isNaN(ms) ? 0 : Math.floor(ms / 1000);
  }

  // 转换为 GraspRoad 要求的 {x, y, sp, ag, tm}
  // 高德接口约定：首点 tm 必须是 Unix 秒级时间戳，其余点为相对首点的秒差。
  function makeInput(chunk) {
    var base = 0;
    if (chunk.length) base = toUnix(chunk[0].t);
    if (!base) {
      for (var i = 0; i < chunk.length; i++) {
        base = toUnix(chunk[i].t);
        if (base) break;
      }
    }
    if (!base) base = Math.floor(Date.now() / 1000);
    return chunk.map(function (p, i) {
      var t = toUnix(p.t);
      var tm = 0;
      if (i === 0) {
        tm = t || base;
      } else if (t) {
        tm = Math.max(0, t - base);
      }
      return {
        x: p.lng,
        y: p.lat,
        sp: Math.max(0, Math.round(Number(p.speed) || 0)),
        ag: DIR_DEG[p.dir] || 0,
        tm: tm
      };
    });
  }

  // 两点间近似距离（米）
  function distM(ax, ay, bx, by) {
    var dx = (ax - bx) * Math.cos(by * Math.PI / 180);
    var dy = ay - by;
    return Math.sqrt(dx * dx + dy * dy) * 111320;
  }

  // 整段几乎静止（全部点都在首点 50 米内）时无需调用纠偏，直接使用原点
  function isStationary(chunk) {
    var p0 = chunk[0];
    for (var i = 1; i < chunk.length; i++) {
      if (distM(chunk[i].lng, chunk[i].lat, p0.lng, p0.lat) > 50) return false;
    }
    return true;
  }

  var MIN_SPLIT_LEN = 16;          // 小于等于该点数仍不完整则降级为直线
  var MAX_ENDPOINT_GAP = 200;      // 纠偏结果首尾与输入首尾最大允许偏差（米）
  var MAX_ORIGIN_DIST = 1000;      // 输入点到纠偏路径最大允许偏差（米）

  /**
   * 把本块的原始采样点映射到纠偏路径索引，并统计偏离距离。
   * 两条序列都按时间有序，因此强制映射单调不回退，避免车辆折返时
   * 最近点搜索把某个原始点吸到远处的路径段上。
   * 原始采样点使用 lng/lat，纠偏结果使用 x/y，这里统一取值。
   */
  function mapChunk(origin, snapped, offset) {
    var out = [], prev = 0, maxDist = 0;
    for (var i = 0; i < origin.length; i++) {
      var ox = origin[i].x != null ? origin[i].x : origin[i].lng;
      var oy = origin[i].y != null ? origin[i].y : origin[i].lat;
      var best = 0, bd = Infinity;
      for (var j = 0; j < snapped.length; j++) {
        var dx = ox - snapped[j].x, dy = oy - snapped[j].y;
        var d = dx * dx + dy * dy;
        if (d < bd) { bd = d; best = j; }
      }
      if (best < prev) best = prev;
      var dist = distM(ox, oy, snapped[best].x, snapped[best].y);
      if (dist > maxDist) maxDist = dist;
      out.push(offset + best);
      prev = best;
    }
    return { index: out, maxDist: maxDist };
  }

  // 校验纠偏结果质量：首尾贴合，且所有输入点都被纠偏路径覆盖
  // （纠偏路径在长直路段相邻顶点可相隔数公里，因此不做相邻点间距限制）
  function evaluateSnapped(chunk, pts) {
    if (!pts || pts.length < 2) return { ok: false, reason: 'empty' };
    var first = chunk[0], last = chunk[chunk.length - 1];
    var sgap = distM(pts[0].x, pts[0].y, first.lng, first.lat);
    var egap = distM(pts[pts.length - 1].x, pts[pts.length - 1].y, last.lng, last.lat);
    if (sgap > MAX_ENDPOINT_GAP || egap > MAX_ENDPOINT_GAP) {
      return { ok: false, reason: 'endpoint', sgap: sgap, egap: egap };
    }
    var mapped = mapChunk(chunk, pts, 0);
    if (mapped.maxDist > MAX_ORIGIN_DIST) {
      return { ok: false, reason: 'coverage', maxDist: mapped.maxDist };
    }
    return { ok: true, mapped: mapped.index };
  }

  function rawPath(chunk) {
    return chunk.map(function (p) { return { x: p.lng, y: p.lat }; });
  }

  function rawIndex(n) {
    var out = new Array(n);
    for (var i = 0; i < n; i++) out[i] = i;
    return out;
  }

  // 局部降级汇总为一条提示：极小片段（如停车场/服务区内的低速漂移）纠偏本身
  // 就会偏离真实位置，保留原始连线是预期行为，不应逐段刷屏。
  function logFallbacks(list, totalPts) {
    var pts = 0;
    for (var i = 0; i < list.length; i++) pts += list[i].count;
    var sample = list.map(function (f) {
      return (f.from || '?').slice(5, 16) + ' ' + f.reason + '(' + f.count + '点' +
        (f.maxDist != null ? ',偏离' + f.maxDist + 'm' : '') +
        (f.sgap != null ? ',首尾' + f.sgap + '/' + f.egap + 'm' : '') + ')';
    }).join('；');
    console.info('[haul-snap] ' + list.length + ' 处局部保留原始轨迹（共 ' + pts + '/' + totalPts +
      ' 采样点，占比 ' + (totalPts ? (pts / totalPts * 100).toFixed(1) : '0') + '%）：' + sample);
  }

  function requestSnap(g, chunk, cb) {
    try {
      g.driving(makeInput(chunk), function (e, result) {
        var pts = null;
        if (!e && result && result.data && result.data.points && result.data.points.length) {
          pts = result.data.points.map(function (q) { return { x: q.x, y: q.y }; });
        }
        cb(pts, e || (result && result.errcode) || null);
      });
    } catch (e2) {
      cb(null, e2);
    }
  }

  /**
   * 对整条轨迹做道路吸附。
   * @param points  /api/track-data 返回的采样点数组
   * @param onProgress (done, total) => void
   * @param onDone (err, result) => void
   *        result = { path: [{x,y}], index: [int], failed: int }
   *        index[i] 是采样点 i 在 path 上的位置；failed 为整体降级的顶层分块数
   */
  function snap(points, onProgress, onDone) {
    ensurePlugin(function (err, g) {
      if (err) { onDone(err, null); return; }

      var path = [], index = [], failed = 0;
      var fallbacks = [];
      var total = Math.ceil(points.length / CHUNK_SIZE);
      var k = 0;

      // mappedRel 为相对本段路径起点的索引，追加时加上当前偏移
      function appendLeaf(chunk, pts, mappedRel) {
        var offset = path.length;
        for (var i = 0; i < pts.length; i++) path.push(pts[i]);
        for (var j = 0; j < mappedRel.length; j++) index.push(offset + mappedRel[j]);
      }

      // 处理一个分块：结果不完整时二分重试，最小粒度仍失败则降级为原始连线
      // base 为该块在整条轨迹采样点中的起始下标（用于记录降级区段）
      // cb(anyOk)：该分块下是否有任一子段成功纠偏
      function snapChunk(chunk, base, cb) {
        // 静止片段不请求纠偏（服务对全静止序列会返回错误），直接按原点连线并通过
        if (isStationary(chunk)) {
          appendLeaf(chunk, rawPath(chunk), rawIndex(chunk.length));
          cb(true);
          return;
        }
        requestSnap(g, chunk, function (pts, errInfo) {
          var ev = evaluateSnapped(chunk, pts);
          if (ev.ok) {
            appendLeaf(chunk, pts, ev.mapped);
            cb(true);
            return;
          }
          if (chunk.length > MIN_SPLIT_LEN) {
            var mid = Math.floor(chunk.length / 2);
            snapChunk(chunk.slice(0, mid), base, function (okLeft) {
              snapChunk(chunk.slice(mid), base + mid, function (okRight) {
                cb(okLeft || okRight);
              });
            });
            return;
          }
          fallbacks.push({
            index: base,
            count: chunk.length,
            reason: ev.reason,
            from: chunk[0].t,
            to: chunk[chunk.length - 1].t,
            lng: chunk[Math.floor(chunk.length / 2)].lng,
            lat: chunk[Math.floor(chunk.length / 2)].lat,
            sgap: ev.sgap != null ? Math.round(ev.sgap) : undefined,
            egap: ev.egap != null ? Math.round(ev.egap) : undefined,
            maxDist: ev.maxDist != null ? Math.round(ev.maxDist) : undefined,
            err: errInfo || undefined
          });
          appendLeaf(chunk, rawPath(chunk), rawIndex(chunk.length));
          cb(false);
        });
      }

      function next() {
        if (k >= total) {
          if (failed > 0 && failed === total) {
            onDone(new Error('道路吸附服务未返回有效结果'), null);
          } else {
            if (fallbacks.length) logFallbacks(fallbacks, points.length);
            onDone(null, { path: path, index: index, failed: failed, fallbacks: fallbacks });
          }
          return;
        }
        if (onProgress) onProgress(k + 1, total);
        var chunk = points.slice(k * CHUNK_SIZE, Math.min(points.length, (k + 1) * CHUNK_SIZE));
        snapChunk(chunk, k * CHUNK_SIZE, function (anyOk) {
          if (!anyOk) failed++;
          k++;
          // 让出主线程，分块请求期间界面仍可拖动/播放
          setTimeout(next, 0);
        });
      }

      next();
    });
  }

  global.haulTrackSnap = { snap: snap, chunkSize: CHUNK_SIZE };
})(window);
