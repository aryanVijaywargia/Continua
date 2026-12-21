// Shared drawing kit: flat faces, ink edges, an orthographic camera and one time value.
import * as THREE from 'three';
import { LineSegments2 } from 'three/addons/lines/LineSegments2.js';
import { LineSegmentsGeometry } from 'three/addons/lines/LineSegmentsGeometry.js';
import { LineMaterial } from 'three/addons/lines/LineMaterial.js';

export { THREE };
export const W = 1920;
export const H = 1080;
export const C = {
  ground: '#f4f5f0', paper: '#fbfcf9', ink: '#12161a', line: '#c9cdc4',
  llm: '#2438d8', tool: '#454d54', err: '#cc2e1c', hl: '#ffec80', muted: '#6b737a',
};

/** Face colors of the dark parts. */
export const DARK = { top: '#39424a', front: '#20272c', side: '#101417', edgeColor: '#4a545c', edgeWidth: 1.8 };

export const clamp = (x, a = 0, b = 1) => Math.min(b, Math.max(a, x));
export const lerp = (a, b, k) => a + (b - a) * k;
export const span = (t, a, b) => clamp((t - a) / (b - a));
export const inOut = (k) => (k < 0.5 ? 4 * k ** 3 : 1 - (-2 * k + 2) ** 3 / 2);
export const out = (k) => 1 - (1 - k) ** 4;
export const into = (k) => k ** 3;
/** A damped spring from 0 to 1. */
export const spring = (k, bounces = 2.2, damp = 6) =>
  k <= 0 ? 0 : k >= 1 ? 1 : 1 - Math.exp(-damp * k) * Math.cos(bounces * Math.PI * k) * (1 - k);

export async function fonts() {
  const faces = [
    ['Mono', '../assets/fonts/ibm-plex-mono-latin-400-normal.woff2', '400'],
    ['Mono', '../assets/fonts/ibm-plex-mono-latin-500-normal.woff2', '500'],
    ['Cond', '../assets/fonts/ibm-plex-sans-condensed-latin-600-normal.woff2', '600'],
  ];
  for (const [family, url, weight] of faces) {
    const face = new FontFace(family, `url(${url})`, { weight });
    document.fonts.add(await face.load());
  }
}

const shade = (hex, k) => {
  const c = new THREE.Color(hex);
  return k >= 1 ? c.lerp(new THREE.Color('#ffffff'), k - 1) : c.multiplyScalar(k);
};

const edgeMaterials = new Map();
export function edgeMaterial(color = C.ink, width = 2.6) {
  const key = color + width;
  if (!edgeMaterials.has(key)) {
    const m = new LineMaterial({ color, linewidth: width });
    m.resolution.set(W, H);
    edgeMaterials.set(key, m);
  }
  return edgeMaterials.get(key);
}

export function edges(geometry, color, width, angle = 25) {
  const g = new LineSegmentsGeometry();
  g.setPositions(new THREE.EdgesGeometry(geometry, angle).attributes.position.array);
  return new LineSegments2(g, edgeMaterial(color, width));
}

/** Six flat face colors: right, left, top, bottom, front, back. */
export function faces(color, { top = 1, front = 0.86, side = 0.7 } = {}) {
  return [side, side, top, 0.5, front, front].map(
    (k) => new THREE.MeshBasicMaterial({ color: typeof k === 'string' ? k : shade(color, k), polygonOffset: true, polygonOffsetFactor: 1, polygonOffsetUnits: 1 }),
  );
}

export function box(w, h, d, color, opt = {}) {
  const geometry = new THREE.BoxGeometry(w, h, d);
  const group = new THREE.Group();
  const mesh = new THREE.Mesh(geometry, faces(color, opt));
  mesh.castShadow = opt.cast !== false;
  group.add(mesh);
  if (opt.edge !== false) group.add(edges(geometry, opt.edgeColor, opt.edgeWidth));
  group.mesh = mesh;
  return group;
}

/** A flat texture that is drawn with a 2D canvas. */
export function sheet(w, h, scale, draw) {
  const canvas = document.createElement('canvas');
  canvas.width = Math.round(w * scale);
  canvas.height = Math.round(h * scale);
  const g = canvas.getContext('2d');
  const texture = new THREE.CanvasTexture(canvas);
  texture.colorSpace = THREE.SRGBColorSpace;
  texture.anisotropy = 16;
  texture.minFilter = THREE.LinearMipmapLinearFilter;
  const paint = (...args) => {
    g.setTransform(1, 0, 0, 1, 0, 0);
    g.clearRect(0, 0, canvas.width, canvas.height);
    g.scale(scale, scale);
    draw(g, ...args);
    texture.needsUpdate = true;
  };
  paint();
  return { texture, paint, canvas };
}

/** A plane that lies on top of something and faces up, with text that reads along x. */
export function decal(w, d, texture, opt = {}) {
  const m = new THREE.Mesh(
    new THREE.PlaneGeometry(w, d),
    new THREE.MeshBasicMaterial({ map: texture, transparent: true, side: opt.side ?? THREE.FrontSide, depthWrite: false }),
  );
  if (!opt.upright) m.rotation.x = -Math.PI / 2;
  return m;
}

export function stage(background) {
  const renderer = new THREE.WebGLRenderer({ antialias: true, preserveDrawingBuffer: true });
  renderer.setPixelRatio(1);
  renderer.setSize(W, H);
  renderer.shadowMap.enabled = true;
  renderer.shadowMap.type = THREE.BasicShadowMap;
  document.body.append(renderer.domElement);
  const scene = new THREE.Scene();
  scene.background = new THREE.Color(background);
  const camera = new THREE.OrthographicCamera(-1, 1, 1, -1, -200, 400);
  const sun = new THREE.DirectionalLight('#ffffff', 1);
  sun.castShadow = true;
  sun.shadow.mapSize.set(8192, 8192);
  Object.assign(sun.shadow.camera, { left: -26, right: 26, top: 26, bottom: -26, near: 1, far: 120 });
  sun.shadow.bias = -0.0006;
  scene.add(sun, sun.target);
  /** Azimuth and elevation in degrees. The up vector never flips, also not at 90 degrees. */
  const look = (az, el, height, x, y, z) => {
    const a = (az * Math.PI) / 180;
    const e = (el * Math.PI) / 180;
    camera.up.set(-Math.sin(e) * Math.sin(a), Math.cos(e), -Math.sin(e) * Math.cos(a));
    camera.position.set(x + 60 * Math.cos(e) * Math.sin(a), y + 60 * Math.sin(e), z + 60 * Math.cos(e) * Math.cos(a));
    camera.lookAt(x, y, z);
    const half = height / 2;
    Object.assign(camera, { left: (-half * W) / H, right: (half * W) / H, top: half, bottom: -half });
    camera.updateProjectionMatrix();
  };
  return { renderer, scene, camera, sun, look, draw: () => renderer.render(scene, camera) };
}

export function shadowPlane(w, d, opacity = 0.16) {
  const m = new THREE.Mesh(new THREE.PlaneGeometry(w, d), new THREE.ShadowMaterial({ opacity, color: C.ink, depthWrite: false }));
  m.rotation.x = -Math.PI / 2;
  m.receiveShadow = true;
  return m;
}
