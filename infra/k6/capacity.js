// Capacity test (k6): how many screens per second one server can serve before it slows down.
// Each iteration = one screen a signed-in user opens (weighted mix of the real app: Today, task list,
// offline sync, search, stock, reports, a new activity). Open model: k6 starts screens at a fixed
// rate no matter how slow the server is, so queueing shows up the way it would with real users.
//
//   docker run --rm -i --network host -e BASE_URL=https://app.zenoagri.com -e DEMO_PASSWORD=... \
//     -e PEAK=40 grafana/k6 run - < infra/k6/capacity.js
//
// Needs the demo org (DEMO_ENABLED=true). Each simulated user gets its own X-Forwarded-For so the
// per-IP limiter (300/min) sees many users, as in production; the API must trust the proxy hop.
// Env: BASE_URL, DEMO_PASSWORD, PEAK (screens/s at the top step), STEP (s per step), USERS.
import http from "k6/http";
import { check } from "k6";
import { Trend } from "k6/metrics";

const BASE = __ENV.BASE_URL || "http://localhost:8080";
const PEAK = Number(__ENV.PEAK || 40);
const STEP = Number(__ENV.STEP || 60);
const USERS = Number(__ENV.USERS || 20);
const YEAR = new Date().getFullYear();

const screen = {};
for (const n of ["today", "tasks", "sync", "search", "stock", "summary", "pnl", "start", "create"]) {
  screen[n] = new Trend(`screen_${n}`, true);
}

// 8 equal steps from PEAK/8 to PEAK
const stages = [];
for (let i = 1; i <= 8; i++) {
  stages.push({ target: Math.round((PEAK * i) / 8), duration: "10s" });
  stages.push({ target: Math.round((PEAK * i) / 8), duration: `${STEP}s` });
}

export const options = {
  setupTimeout: "120s",
  scenarios: {
    screens: {
      executor: "ramping-arrival-rate",
      startRate: 1,
      timeUnit: "1s",
      preAllocatedVUs: 50,
      maxVUs: 400,
      stages,
    },
  },
  summaryTrendStats: ["avg", "med", "p(95)", "p(99)", "max"],
};

const ip = (i) => `10.${(i >> 8) & 255}.${i & 255}.${(i * 7) % 250 + 2}`;

export function setup() {
  const sessions = [];
  for (let i = 0; i < USERS; i++) {
    const username = i % 3 === 0 ? "demo.worker" : "demo.reviewer";
    const r = http.post(`${BASE}/v1/auth/login`, JSON.stringify({ username, password: __ENV.DEMO_PASSWORD }), {
      headers: { "Content-Type": "application/json", "X-Forwarded-For": ip(i + 1000) },
    });
    if (r.status !== 200) throw new Error(`login ${username}: ${r.status} ${r.body}`);
    sessions.push({ token: r.json("access_token"), ip: ip(i), owner: username === "demo.reviewer" });
  }
  // a template activity to copy for writes
  const h = { headers: { Authorization: `Bearer ${sessions[1].token}` } };
  const a = http.get(`${BASE}/v1/activities?limit=1`, h).json("items.0");
  return { sessions, tpl: a ? { type: a.type, farm_id: a.farm_id } : null };
}

const mix = [
  ["today", 20], ["tasks", 18], ["sync", 15], ["search", 10], ["stock", 10],
  ["start", 7], ["summary", 5], ["pnl", 5], ["create", 10],
];
const total = mix.reduce((s, m) => s + m[1], 0);

export default function (data) {
  const s = data.sessions[Math.floor(Math.random() * data.sessions.length)];
  const p = { headers: { Authorization: `Bearer ${s.token}`, "X-Forwarded-For": s.ip, "Content-Type": "application/json" } };
  let roll = Math.random() * total, name = mix[0][0];
  for (const [n, w] of mix) { if ((roll -= w) < 0) { name = n; break; } }
  if ((name === "summary" || name === "pnl" || name === "stock") && !s.owner) name = "today";
  if (name === "create" && !data.tpl) name = "tasks";

  const t0 = Date.now();
  let rs = [];
  switch (name) {
    case "today": rs = [http.get(`${BASE}/v1/today`, p)]; break;
    case "tasks": rs = [http.get(`${BASE}/v1/activities?limit=50&sort=-updated_at`, p)]; break;
    case "sync": rs = [http.get(`${BASE}/v1/work-sync?since=${new Date(Date.now() - 120e3).toISOString()}`, p)]; break;
    case "search": rs = [http.get(`${BASE}/v1/search?q=${["to", "ma", "ur", "dr", "fi"][Math.floor(Math.random() * 5)]}`, p)]; break;
    case "stock": rs = [http.get(`${BASE}/v1/items?limit=50`, p)]; break;
    case "summary": rs = [http.get(`${BASE}/v1/insights/summary?year=${YEAR}`, p)]; break;
    case "pnl": rs = [http.get(`${BASE}/v1/ledger/reports/profit-loss?from=${YEAR}-01-01&to=${YEAR}-12-31`, p)]; break;
    case "start": // app opens: who am I, what may I do, org formats
      rs = http.batch([
        ["GET", `${BASE}/v1/me`, null, p], ["GET", `${BASE}/v1/org/access`, null, p], ["GET", `${BASE}/v1/org`, null, p],
      ]);
      break;
    case "create":
      rs = [http.post(`${BASE}/v1/activities`, JSON.stringify({ ...data.tpl, notes: "load test", status: "done" }), p)];
      break;
  }
  screen[name].add(Date.now() - t0);
  for (const r of rs) check(r, { [`${name} 2xx`]: (x) => x.status >= 200 && x.status < 300 });
}
