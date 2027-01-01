import { Subjects } from "@shared/daemon/subjects"

// One daemon request on a tags.* subject; each client supplies its own
// transport (the desktop's Bun proxy, or the Web UI's NATS session).
export type TagsRequest = (subject: string, payload: unknown) => Promise<unknown>

// TagStreamer names a Streamer the way Tags store it.
export type TagStreamer = { platform: string; username: string }

// TagsMethods are the DaemonClient's Tag calls, built once over a client's
// transport. Every Tag arrives through the snapshot (snapshot.tags), so none of
// them needs a reply beyond success.
export type TagsMethods = {
  // assignTags adds and removes Tags on each Streamer, creating missing ones.
  assignTags(streamers: TagStreamer[], add: string[], remove: string[]): Promise<void>
  createTag(name: string, color?: string): Promise<void>
  // renameTag refuses a name another Tag has unless merge is set, which moves
  // that Tag's Streamers into it.
  renameTag(name: string, to: string, merge: boolean): Promise<void>
  deleteTag(name: string): Promise<void>
  // setTagColor sets one of TAG_COLORS, or "" for gray.
  setTagColor(name: string, color: string): Promise<void>
}

export function tagsMethods(request: TagsRequest): TagsMethods {
  return {
    assignTags: async (streamers, add, remove) => {
      await request(Subjects.tagsAssign, {
        streamers: streamers.map(({ platform, username }) => ({ platform, username })),
        add,
        remove,
      })
    },
    createTag: async (name, color) => {
      await request(Subjects.tagsCreate, { name, color })
    },
    renameTag: async (name, to, merge) => {
      await request(Subjects.tagsRename, { name, to, merge })
    },
    deleteTag: async (name) => {
      await request(Subjects.tagsDelete, { name })
    },
    setTagColor: async (name, color) => {
      await request(Subjects.tagsColor, { name, color })
    },
  }
}
