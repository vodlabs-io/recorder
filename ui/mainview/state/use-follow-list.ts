import { useCallback, useEffect, useRef, useState } from "react"
import { getDaemonClient } from "@/lib/daemon"
import {
  EMPTY_FOLLOW_LIST,
  addFollowsPage,
  readFollows,
  type FollowList,
  type ReadEnd,
} from "@/lib/follows"

// useFollowList reads who the user follows on a platform for as long as the
// component using it is shown, and keeps the list nowhere else. end is null
// while reading; readOn goes on from there.
export function useFollowList(platform: string): {
  list: FollowList
  end: ReadEnd | null
  readOn: () => void
} {
  const [list, setList] = useState<FollowList>(EMPTY_FOLLOW_LIST)
  const [end, setEnd] = useState<ReadEnd | null>(null)
  // The reading whose pages still count. A new one, or none, drops the rest.
  const current = useRef(0)

  const read = useCallback(
    async (from: string | undefined) => {
      const mine = ++current.current
      setEnd(null)
      const result = await readFollows(
        (page) => getDaemonClient().getFollows(platform, page),
        from,
        (page) => {
          if (current.current !== mine) return false
          setList((l) => addFollowsPage(l, page))
          return true
        },
      )
      if (result && current.current === mine) setEnd(result)
    },
    [platform],
  )

  useEffect(() => {
    setList(EMPTY_FOLLOW_LIST)
    void read(undefined)
    return () => {
      current.current++
    }
  }, [read])

  const readOn = useCallback(() => {
    if (end && end.state !== "done") void read(end.next)
  }, [end, read])

  return { list, end, readOn }
}
