import { getStore } from "@netlify/blobs"

/** What the owner has decided: live, paused (no new downloads) or ended (the apps stop too). */
export type Status = { state: "live" | "paused" | "ended"; message: string; link: string }

export const store = () => getStore({ name: "trickcast", consistency: "strong" })

export async function status(): Promise<Status> {
  return (await store().get("status", { type: "json" })) ?? { state: "live", message: "", link: "" }
}
