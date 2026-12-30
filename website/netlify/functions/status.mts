import { status } from "../../lib/status.mts"

/** Asked by the website and by every TrickCast app when it opens. */
export default async () =>
  Response.json(await status(), { headers: { "Cache-Control": "public, max-age=0, must-revalidate", "Netlify-CDN-Cache-Control": "public, max-age=30" } })

export const config = { path: "/api/status" }
