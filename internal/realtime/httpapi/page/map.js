// The map: the pins, the driver that glides between positions and the camera.

import { icon } from './icons.js';

const TRAIL_LIMIT = 500;

const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)');
const latLng = (point) => L.latLng(point.latitude, point.longitude);

// onFollow is told when the camera stops or starts following the pins.
export function createMap(element, tileURL, onFollow) {
  const map = L.map(element, { zoomSnap: 0.5, zoomControl: false }).setView([-23.55, -46.63], 13);
  // Below, because the arrival notice covers the top.
  L.control.zoom({ position: 'bottomright', zoomInTitle: 'Aproximar', zoomOutTitle: 'Afastar' }).addTo(map);
  map.attributionControl.setPrefix(false);
  map.attributionControl.addAttribution(
    '<a href="https://www.openstreetmap.org/copyright" target="_blank" rel="noopener">© OpenStreetMap</a>',
  );
  if (tileURL) {
    // The policy of the OpenStreetMap servers requires a Referer. Only the origin
    // of this page is sent to them.
    L.tileLayer(tileURL, { maxZoom: 19, referrerPolicy: 'origin' }).addTo(map);
  }

  const pins = {};
  // Where the driver has been, and a straight line to where the order goes.
  const trail = L.polyline([], { className: 'trail', interactive: false }).addTo(map);
  const ahead = L.polyline([], { className: 'ahead', interactive: false }).addTo(map);
  let travelled = [];
  let animation = 0;
  let lastRecorded = 0;
  let framed = '';
  let following = true;

  function follow(value) {
    if (following === value) return;
    following = value;
    onFollow(value);
  }
  const release = () => follow(false);
  map.on('dragstart', release);
  for (const type of ['wheel', 'dblclick']) element.addEventListener(type, release, { passive: true });
  // In the capture phase: Leaflet keeps the click from going up.
  element.querySelector('.leaflet-control-zoom').addEventListener('click', release, true);

  // Moves the camera only when a pin appears or leaves, or one leaves the view.
  // With force, it always does.
  function frame(force = false) {
    map.invalidateSize({ animate: false }); // the space around may have changed
    const points = Object.values(pins).map((pin) => pin.getLatLng());
    if (!points.length || !element.offsetHeight) return;
    const kinds = Object.keys(pins).sort().join();
    if (!force && kinds === framed && (!following || points.every((p) => map.getBounds().contains(p)))) return;
    framed = kinds;
    follow(true);
    map.fitBounds(L.latLngBounds(points), { padding: [48, 48], maxZoom: 16, animate: false });
  }

  function removePin(key) {
    pins[key]?.remove();
    delete pins[key];
  }

  function pin(key, point, { kind = key, drawing, title, onClick }) {
    removePin(key);
    const heading = kind === 'driver' ? '<span class="heading"></span>' : '';
    pins[key] = L.marker(latLng(point), {
      icon: L.divIcon({ className: `pin pin-${kind}`, html: heading + icon(drawing), iconSize: [40, 40] }),
      title,
      interactive: Boolean(onClick),
      keyboard: false,
      zIndexOffset: kind === 'driver' ? 1000 : 0,
    }).addTo(map);
    if (onClick) pins[key].on('click', onClick);
  }

  function draw(at) {
    trail.setLatLngs([...travelled, at]);
    ahead.setLatLngs(pins.dropoff ? [at, pins.dropoff.getLatLng()] : []);
  }

  // Turns the little arrow to where the driver goes.
  function turn(from, to) {
    const a = map.project(from);
    const b = map.project(to);
    if (a.equals(b)) return;
    const degrees = (Math.atan2(b.x - a.x, a.y - b.y) * 180) / Math.PI;
    pins.driver.getElement().querySelector('.heading').style.transform = `rotate(${degrees}deg)`;
  }

  // Positions arrive every few seconds, and the driver glides between them.
  function drive(position) {
    const to = latLng(position);
    const recorded = Date.parse(position.recorded_at);
    const duration = Math.min(Math.max(recorded - lastRecorded, 500), 4000);
    lastRecorded = recorded;
    if (!pins.driver) {
      pin('driver', position, { drawing: 'scooter', title: 'Entregador' });
      travelled = [to];
      draw(to);
      frame();
      return;
    }
    cancelAnimationFrame(animation);
    const from = pins.driver.getLatLng();
    travelled.push(from);
    travelled = travelled.slice(-TRAIL_LIMIT);
    turn(from, to);
    const start = performance.now();
    const step = (now) => {
      const done = reducedMotion.matches ? 1 : Math.min(Math.max((now - start) / duration, 0), 1);
      const at = L.latLng(from.lat + (to.lat - from.lat) * done, from.lng + (to.lng - from.lng) * done);
      pins.driver.setLatLng(at);
      draw(at);
      if (done < 1) animation = requestAnimationFrame(step);
      else frame();
    };
    step(start);
  }

  function stopDriving() {
    cancelAnimationFrame(animation);
    removePin('driver');
    travelled = [];
    trail.setLatLngs([]);
    ahead.setLatLngs([]);
  }

  return {
    pin,
    removePin,
    frame,
    drive,
    stopDriving,
    has: (key) => Boolean(pins[key]),
    onClick: (listener) => map.on('click', ({ latlng }) => listener({ latitude: latlng.lat, longitude: latlng.lng })),
  };
}
