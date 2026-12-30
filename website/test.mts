// Runs the functions against a local store. npm test
import assert from "node:assert"
import { mkdtempSync } from "node:fs"
import { createHash, randomBytes } from "node:crypto"
import { BlobsServer } from "@netlify/blobs/server"

const token = "local", server = new BlobsServer({ directory: mkdtempSync("/tmp/blobs-"), token })
const { port } = await server.start()
const edgeURL = `http://localhost:${port}`
;(globalThis as any).netlifyBlobsContext = Buffer.from(JSON.stringify({ edgeURL, uncachedEdgeURL: edgeURL, token, siteID: "test" })).toString("base64")
const env: Record<string, string> = {}
;(globalThis as any).Netlify = { env: { get: (k: string) => env[k] } }
const secret = randomBytes(8).toString("hex"), first = randomBytes(8).toString("hex"), second = randomBytes(8).toString("hex")
const sha = (t: string) => createHash("sha256").update(t).digest("hex")
const owner = (await import("./netlify/functions/owner.mts")).default, look = (await import("./netlify/functions/status.mts")).default, get = (await import("./netlify/functions/get.mts")).default
let jar = ""
const ask = async (body: object, cookie = jar) => {
  const r = await owner(new Request("https://x/api/owner", { method: "POST", headers: { "content-type": "application/json", cookie }, body: JSON.stringify(body) }))
  return { code: r.status, set: r.headers.get("set-cookie")?.split(";")[0] ?? "", ...(await r.json()) }
}
const where = async (what: string) => (await get(new Request("https://x"), { params: { what } })).headers.get("location")
assert.equal((await ask({ do: "setup", secret: "", password: first })).code, 403) // nothing set up yet
env.OWNER_SETUP = sha(secret)
assert.equal((await ask({ do: "setup", secret: "wrong", password: first })).code, 403)
assert.equal((await ask({ do: "setup", secret, password: "short" })).code, 400)
assert.equal((await ask({ do: "set", state: "ended" })).code, 403)
assert.equal((await ask({ do: "setup", secret, password: first })).code, 200)
assert.equal((await ask({ do: "setup", secret, password: second })).code, 403) // once only
assert.equal((await ask({ do: "signin", password: second })).code, 403)
jar = (await ask({ do: "signin", password: first })).set
assert.equal((await ask({ do: "look" })).in, true)
assert.equal((await ask({ do: "look" }, jar.slice(0, -1) + (jar.endsWith("0") ? "1" : "0"))).in, false)
assert.match((await where("android"))!, /TrickCast\.apk$/)
assert.equal(await where("constructor"), "/")
assert.equal((await ask({ do: "set", state: "ended", link: "javascript:alert(1)" })).code, 400)
assert.equal((await ask({ do: "set", state: "ended", message: "Bye", link: "https://example.com" })).state, "ended")
assert.deepEqual(await (await look()).json(), { state: "ended", message: "Bye", link: "https://example.com" })
assert.equal(await where("android"), "/")
env.OWNER_SETUP = sha("another") // a forgotten password
const old = jar
assert.equal((await ask({ do: "setup", secret: "another", password: second })).code, 200)
assert.equal((await ask({ do: "look" }, old)).in, false)
assert.equal((await ask({ do: "signin", password: first })).code, 403)
console.log("ok")
await server.stop(); process.exit(0)
