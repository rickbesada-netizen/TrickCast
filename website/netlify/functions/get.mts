import { status } from "../../lib/status.mts"

const files: Record<string, string> = {
  android: "TrickCast.apk", windows: "TrickCast.exe", mac: "TrickCast-Mac.zip", iphone: "TrickCast-iPhone.ipa",
  linux: "TrickCast-Linux.tar.gz", "linux-arm": "TrickCast-Linux-ARM.tar.gz",
}

/** The download buttons: the newest published build, unless the owner has stopped downloads. */
export default async (_: Request, context: { params: Record<string, string> }) => {
  const file = Object.hasOwn(files, context.params.what) ? files[context.params.what] : null
  const open = file && (await status()).state === "live"
  return new Response(null, { status: 302, headers: { "Cache-Control": "no-store",
    Location: open ? `https://github.com/rickbesada-netizen/TrickCast/releases/download/latest/${file}` : "/" } })
}

export const config = { path: "/get/:what" }
