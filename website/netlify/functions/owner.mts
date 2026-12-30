import { createHash, createHmac, randomBytes, scryptSync, timingSafeEqual } from "node:crypto"
import { status, store, type Status } from "../../lib/status.mts"

// The owner picks a password through a one-time link. OWNER_SETUP holds the SHA-256 of that link's secret; a new
// value there makes a new link, which is how a forgotten password is replaced.
type Owner = { salt: string; hash: string; key: string; setup: string }
const DAYS = 30
const sha = (text: string) => createHash("sha256").update(text).digest("hex")
const same = (a: string, b: string) => timingSafeEqual(Buffer.from(sha(a)), Buffer.from(sha(b)))
const hashed = (password: string, salt: string) => scryptSync(password, salt, 32).toString("hex")
const sign = (until: string, key: string) => createHmac("sha256", key).update(until).digest("hex")
const answer = (body: object, code = 200, cookie = "") =>
  Response.json(body, { status: code, headers: { "Cache-Control": "no-store", ...(cookie && { "Set-Cookie": cookie }) } })
const no = (error: string, code = 400) => answer({ error }, code)
const cookie = (value: string, age: number) => `owner=${value}; Path=/api/owner; Max-Age=${age}; HttpOnly; Secure; SameSite=Strict`

function session(owner: Owner) {
  const until = String(Date.now() + DAYS * 86_400_000)
  return cookie(`${until}.${sign(until, owner.key)}`, DAYS * 86_400)
}

function signedIn(req: Request, owner: Owner | null) {
  const [until, mark] = (/(?:^|;\s*)owner=([^;]+)/.exec(req.headers.get("cookie") ?? "")?.[1] ?? "").split(".")
  return !!owner && !!until && !!mark && Number(until) > Date.now() && same(mark, sign(until, owner.key))
}

export default async (req: Request) => {
  if (!req.headers.get("content-type")?.startsWith("application/json")) return no("Not allowed.", 415)
  const ask = await req.json().catch(() => null)
  if (!ask || typeof ask !== "object") return no("Not understood.")
  const owner: Owner | null = await store().get("owner", { type: "json" })
  const password = typeof ask.password === "string" ? ask.password : ""

  if (ask.do === "setup") {
    const setup = Netlify.env.get("OWNER_SETUP") ?? ""
    if (!setup || typeof ask.secret !== "string" || !same(sha(ask.secret), setup) || owner?.setup === setup)
      return no("This link has been used or is not valid.", 403)
    if (password.length < 10 || password.length > 200) return no("Use at least 10 characters.")
    const salt = randomBytes(16).toString("hex")
    const fresh: Owner = { salt, hash: hashed(password, salt), key: randomBytes(32).toString("hex"), setup }
    if (owner) await store().setJSON("owner", fresh)
    else if (!(await store().setJSON("owner", fresh, { onlyIfNew: true })).modified) return no("This link has been used or is not valid.", 403)
    return answer({ in: true, ...(await status()) }, 200, session(fresh))
  }
  if (ask.do === "signin") {
    if (!owner || password.length > 200 || !same(hashed(password, owner.salt), owner.hash)) return no("That password is not right.", 403)
    return answer({ in: true, ...(await status()) }, 200, session(owner))
  }
  if (ask.do === "signout") return answer({ in: false }, 200, cookie("", 0))
  if (!signedIn(req, owner)) return answer({ in: false }, ask.do === "look" ? 200 : 403)
  if (ask.do === "look") return answer({ in: true, ...(await status()) })
  if (ask.do === "set") {
    const { state, message = "", link = "" } = ask
    if (!["live", "paused", "ended"].includes(state) || typeof message !== "string" || typeof link !== "string") return no("Not understood.")
    if (message.length > 300) return no("Keep the message under 300 characters.")
    if (link && !(URL.canParse(link) && new URL(link).protocol === "https:" && link.length <= 500)) return no("The link has to start with https://")
    const next: Status = { state, message: message.trim(), link }
    await store().setJSON("status", next)
    return answer({ in: true, ...next })
  }
  return no("Not understood.")
}

export const config = { path: "/api/owner", method: "POST", rateLimit: { action: "rate_limit", aggregateBy: ["ip", "domain"], windowSize: 60, windowLimit: 20 } }
