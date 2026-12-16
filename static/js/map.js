/**
 * Haul 车队地图（高德地图 JS API v2）
 * - 从 /api/map-data 拉取车辆与站点数据
 * - 绘制路线折线、站点标记、车辆标记
 * - 与左侧车队列表、右侧详情面板联动
 */
(function () {
  'use strict';

  var map = null;
  var selectedID = 1;
  var overlays = [];
  var initialCenter = [116.40, 39.90];
  var STATUS_CN = { moving: '行驶中', delayed: '延误', idle: '空闲', returning: '返程中' };

  function init() {
    selectedID = Number(window.haulSelectedID) || 1;
    if (typeof AMap === 'undefined') {
      var fb = document.getElementById('map-fallback');
      if (fb) fb.hidden = false;
      return;
    }

    map = new AMap.Map('amap', {
      zoom: 13,
      center: initialCenter,
      mapStyle: 'amap://styles/whitesmoke',
      viewMode: '2D',
      resizeEnable: true
    });
    window.haulMap.map = map;

    bindControls();
    refresh(false);
    setInterval(function () { refresh(false); }, 7000);
  }

  function bindControls() {
    var zi = document.getElementById('amap-zoom-in');
    var zo = document.getElementById('amap-zoom-out');
    var loc = document.getElementById('amap-locate');
    if (zi) zi.addEventListener('click', function () { map.zoomIn(); });
    if (zo) zo.addEventListener('click', function () { map.zoomOut(); });
    if (loc) loc.addEventListener('click', function () {
      var v = window.haulMap.lastVehicle;
      if (v) map.setZoomAndCenter(14, [v.lng, v.lat]);
      else map.setZoomAndCenter(13, initialCenter);
    });
  }

  function clearOverlays() {
    if (!map || !overlays.length) return;
    map.remove(overlays);
    overlays = [];
  }

  function add(overlay) {
    overlays.push(overlay);
    map.add(overlay);
  }

  function toLngLat(p) { return [p.lng, p.lat]; }

  function refresh(follow) {
    if (!map) return;
    fetch('/api/map-data?v=' + selectedID, { cache: 'no-store' })
      .then(function (r) { return r.json(); })
      .then(function (data) {
        selectedID = data.selected;
        window.haulMap.lastVehicle = data.vehicle;
        render(data);
        if (follow && data.vehicle) {
          map.setCenter([data.vehicle.lng, data.vehicle.lat]);
        }
      })
      .catch(function (e) { console.warn('[haul] map-data request failed:', e); });
  }

  function render(data) {
    clearOverlays();
    var route = data.route || [];

    var done = route.filter(function (s) { return s.status === 'delivered'; });
    var next = route.filter(function (s) { return s.status !== 'delivered'; });

    // 已完成路段：深灰虚线
    if (done.length > 1) {
      add(new AMap.Polyline({
        path: done.map(toLngLat),
        strokeColor: '#2A2B2E',
        strokeWeight: 3,
        strokeOpacity: 0.85,
        strokeStyle: 'dashed',
        strokeDasharray: [6, 6],
        lineJoin: 'round',
        zIndex: 20
      }));
    }
    // 待执行路段：正红实线
    if (next.length > 1) {
      add(new AMap.Polyline({
        path: next.map(toLngLat),
        strokeColor: '#D71019',
        strokeWeight: 4,
        strokeOpacity: 1,
        lineJoin: 'round',
        zIndex: 21
      }));
    }
    // 单一站点时至少显示一个标记；路线不连贯时补一段连接线
    if (done.length && next.length) {
      add(new AMap.Polyline({
        path: [toLngLat(done[done.length - 1]), toLngLat(next[0])],
        strokeColor: '#D71019',
        strokeWeight: 4,
        strokeOpacity: 0.9,
        zIndex: 21
      }));
    }

    // 站点标记
    route.forEach(function (s) {
      var cls = s.current ? 'current' : (s.status === 'delivered' ? 'done' : 'pending');
      var marker = new AMap.Marker({
        position: toLngLat(s),
        offset: new AMap.Pixel(-12, -12),
        content: '<div class="amap-stop ' + cls + '"><span>' + s.seq + '</span></div>',
        title: s.name || ('Stop ' + s.seq),
        zIndex: 30
      });
      add(marker);
    });

    // 其它车辆
    (data.vehicles || []).forEach(function (v) {
      if (v.id === data.selected) return;
      var marker = new AMap.Marker({
        position: toLngLat(v),
        offset: new AMap.Pixel(-10, -10),
        content: '<div class="amap-car ' + v.status + '"><i></i></div>',
        title: v.code + ' · ' + (STATUS_CN[v.status] || v.status),
        zIndex: 40
      });
      marker.on('click', function () {
        if (window.selectVehicle) window.selectVehicle(v.id);
      });
      add(marker);
    });

    // 选中车辆：脉冲 + 车牌标签
    var sel = data.vehicle;
    if (sel) {
      var content =
        '<div class="amap-car selected ' + sel.status + '">' +
          '<span class="amap-pulse"></span><i></i>' +
          '<span class="amap-car-label"><b>' + sel.code + '</b> · ' + sel.speed + ' 公里/时</span>' +
        '</div>';
      var marker = new AMap.Marker({
        position: toLngLat(sel),
        offset: new AMap.Pixel(-15, -15),
        content: content,
        title: sel.code,
        zIndex: 60
      });
      marker.on('click', function () {
        if (window.selectVehicle) window.selectVehicle(sel.id);
      });
      add(marker);
    }
  }

  window.haulMap = {
    map: null,
    lastVehicle: null,
    select: function (id) {
      selectedID = Number(id);
      refresh(true);
    },
    refresh: function () { refresh(false); }
  };

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
