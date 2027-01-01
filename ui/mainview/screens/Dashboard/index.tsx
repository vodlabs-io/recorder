import * as React from "react"
import {
  flexRender,
  useTable,
  type ColumnFiltersState,
  type ColumnVisibilityState,
  type PaginationState,
  type SortingState,
} from "@tanstack/react-table"
import { ChevronDown, CirclePlay, CircleSlash, Tag as TagIcon, Trash2, X } from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogAction,
  AlertDialogCancel,
} from "@/components/ui/alert-dialog"
import { TablePagination } from "@/components/table-pagination"
import { ConnectionBanner } from "@/components/connection-banner"
import { RegistrationBanner } from "@/components/registration-banner"
import { ErrorReportsBanner } from "@/components/error-reports-banner"
import { HEVCPlaybackBanner } from "@/components/hevc-playback-banner"
import { ServiceBanner } from "@/components/service-banner"
import { UpdateRequiredBanner } from "@/components/update-required-banner"
import { StreamerOptionsDialog } from "@/components/streamer-options-dialog"
import { TagFilter } from "@/components/tags/tag-filter"
import { TagMenu } from "@/components/tags/tag-picker"
import { appStore } from "@/state/app-state"
import { DEFAULT_COLUMN_VIS, DEFAULT_PAGE_SIZE } from "@/state/prefs"
import { useVodCounts, vodCountKey } from "@/state/vods"
import { useTagFilterPref, useTagIndex, useTags } from "@/state/use-tags"
import {
  compareTagNames,
  matchesTagFilter,
  tagFilterActive,
  tagsOf,
  type TagFilter as TagFilterValue,
} from "@/lib/tags"
import { getDaemonClient, type StreamerView } from "@/lib/daemon"
import { refPayload } from "@shared/daemon/subjects"
import { streamerLabel } from "@shared/streamer-label"
import { platformDisplayName } from "@/data/supported-platforms"
import AddStreamer from "../AddStreamer"
import {
  buildColumns,
  dashboardFeatures,
  rowKey,
  type DashboardRow,
  type RowSelection,
} from "./columns"
import { DashboardEmpty } from "./empty-state"
import { JobCards } from "./job-cards"
import { isMoving } from "./status"

const client = getDaemonClient()

// Survive navigation within the session but not app restarts.
let sessionSorting: SortingState | null = null
let sessionPageIndex = 0
const DEFAULT_SORTING: SortingState = [{ id: "added", desc: true }]

function columnTitleForId(columnId: string): string {
  switch (columnId) {
    case "last_live":
      return "Last Live"
    case "vods":
      return "VODs"
    default:
      return columnId
  }
}

function Dashboard() {
  const streamerList = appStore((state) => state.streamers)
  const connection = appStore((state) => state.connection)
  const disabled = connection.state !== "connected"
  const { counts: vodCounts, hasLoaded: vodsLoaded } = useVodCounts(!disabled)
  const { supported: tagsSupported } = useTags()
  const tagIndex = useTagIndex()
  const [tagFilter, setTagFilter] = useTagFilterPref("dashboard_tag_filter")

  const [confirmRemoveOpen, setConfirmRemoveOpen] = React.useState(false)
  // Which move cancellation is awaiting confirmation: one streamer, the
  // selected ones, or nothing pending. One piece of state drives both entry
  // points, since the warning they need is identical.
  const [cancelMoveTarget, setCancelMoveTarget] = React.useState<
    StreamerView | "selected" | null
  >(null)
  const [optionsStreamer, setOptionsStreamer] =
    React.useState<StreamerView | null>(null)
  const [optionsOpen, setOptionsOpen] = React.useState(false)
  const [sorting, setSorting] = React.useState<SortingState>(
    sessionSorting ?? DEFAULT_SORTING,
  )
  const [columnFilters, setColumnFilters] = React.useState<ColumnFiltersState>(
    [],
  )
  const [columnVisibility, setColumnVisibility] =
    React.useState<ColumnVisibilityState>(DEFAULT_COLUMN_VIS)
  const [pagination, setPagination] = React.useState<PaginationState>({
    pageIndex: sessionPageIndex,
    pageSize: DEFAULT_PAGE_SIZE,
  })
  const [appliedPrefs, setAppliedPrefs] = React.useState(false)
  const prefsHydrated = appStore((state) => state.prefsHydrated)
  const persistPrefs = appStore((state) => state.persistPrefs)

  React.useEffect(() => {
    const state = appStore.getState()
    if (state.prefsHydrated && !appliedPrefs) {
      const vis = state.prefs.dashboard_column_visibility
      if (vis) setColumnVisibility(vis)
      const pageSize = state.prefs.dashboard_page_size
      if (pageSize) setPagination((p) => ({ ...p, pageSize }))
      setAppliedPrefs(true)
    }
  }, [prefsHydrated, appliedPrefs])

  // Someone short of slots wants the Streamers they'd miss least. The column
  // that shows why they come first is only shown for this visit.
  const longestOfflineRequested = appStore((state) => state.longestOfflineRequested)
  React.useEffect(() => {
    if (!longestOfflineRequested || !appliedPrefs) return
    sessionSorting = [
      { id: "last_live", desc: false },
      { id: "added", desc: false },
    ]
    sessionPageIndex = 0
    setSorting(sessionSorting)
    setPagination((p) => ({ ...p, pageIndex: 0 }))
    setColumnVisibility((v) => ({ ...v, last_live: true }))
    appStore.getState().clearLongestOfflineRequest()
  }, [longestOfflineRequested, appliedPrefs])

  function openOptions(s: StreamerView) {
    setOptionsStreamer(s)
    setOptionsOpen(true)
  }

  // The count is folded into the row rather than looked up in the column's
  // accessor: see DashboardRow. A new count map is therefore a new `data`
  // array, which is what makes the table re-read the column.
  const rows = React.useMemo<DashboardRow[]>(
    () =>
      streamerList.map((s) => ({
        ...s,
        vodCount: vodCounts.get(vodCountKey(s.platform, s.username)) ?? 0,
        tags: tagsOf(tagIndex, s.platform, s.username),
      })),
    [streamerList, vodCounts, tagIndex],
  )

  // The Tag filter narrows the rows before the table sees them; search and the
  // platform select narrow them inside it.
  const tagRows = React.useMemo(
    () => (tagFilterActive(tagFilter) ? rows.filter((r) => matchesTagFilter(r.tags, tagFilter)) : rows),
    [rows, tagFilter],
  )

  // How many tracked Streamers each Tag would show, for the filter's list.
  const tagCounts = React.useMemo(() => {
    const counts = new Map<string, number>()
    let untagged = 0
    for (const r of rows) {
      if (r.tags.length === 0) untagged++
      for (const t of r.tags) {
        const key = t.name.toLowerCase()
        counts.set(key, (counts.get(key) ?? 0) + 1)
      }
    }
    return { counts, untagged }
  }, [rows])

  // The selection, for the selection bar's actions. The columns read it through refs, so
  // selecting a row doesn't rebuild them; orderRef and pageRef hold the
  // filtered, sorted rows and the page's rows from this render's table.
  const [selected, setSelected] = React.useState<Set<string>>(() => new Set())
  const selectedRef = React.useRef(selected)
  selectedRef.current = selected
  const orderRef = React.useRef<DashboardRow[]>([])
  const pageRef = React.useRef<DashboardRow[]>([])
  const lastClickedRef = React.useRef<string | null>(null)
  const selection = React.useMemo<RowSelection>(
    () => ({
      isSelected: (row) => selectedRef.current.has(rowKey(row)),
      toggle: (row, shiftKey) => {
        const key = rowKey(row)
        const next = new Set(selectedRef.current)
        const order = orderRef.current
        const from = shiftKey && lastClickedRef.current
          ? order.findIndex((r) => rowKey(r) === lastClickedRef.current)
          : -1
        const to = order.findIndex((r) => rowKey(r) === key)
        if (from !== -1 && to !== -1) {
          // Shift extends from the last row clicked, across pages, in the
          // table's current order.
          const select = !next.has(key)
          const [lo, hi] = from < to ? [from, to] : [to, from]
          for (let i = lo; i <= hi; i++) {
            if (select) next.add(rowKey(order[i]))
            else next.delete(rowKey(order[i]))
          }
        } else if (next.has(key)) {
          next.delete(key)
        } else {
          next.add(key)
        }
        lastClickedRef.current = key
        setSelected(next)
      },
      get pageState() {
        const page = pageRef.current
        const n = page.filter((r) => selectedRef.current.has(rowKey(r))).length
        return n === 0 ? "none" : n === page.length ? "all" : "some"
      },
      togglePage: () => {
        const page = pageRef.current
        const next = new Set(selectedRef.current)
        const all = page.every((r) => next.has(rowKey(r)))
        for (const r of page) {
          if (all) next.delete(rowKey(r))
          else next.add(rowKey(r))
        }
        setSelected(next)
      },
    }),
    [],
  )

  // A Tag chip in a row filters to that Tag. Through a ref, so the columns
  // needn't rebuild when the filter changes.
  const tagClickRef = React.useRef<(name: string) => void>(() => {})

  const columns = React.useMemo(
    () =>
      buildColumns({
        disabled,
        onEditOptions: openOptions,
        onCancelMove: setCancelMoveTarget,
        vodsLoaded,
        onTagClick: (name) => tagClickRef.current(name),
        selection,
      }),
    [disabled, vodsLoaded, selection],
  )


  // Only the platforms actually present in the list are offered as filters.
  const platforms = React.useMemo(() => {
    const set = new Set<string>()
    for (const s of streamerList) {
      if (s.platform) set.add(s.platform)
    }
    return [...set].sort()
  }, [streamerList])

  const table = useTable({
    features: dashboardFeatures,
    data: tagRows,
    columns,
    onSortingChange: (updater) => {
      const next =
        typeof updater === "function" ? updater(sorting) : updater
      sessionSorting = next
      setSorting(next)
    },
    onColumnFiltersChange: setColumnFilters,
    onColumnVisibilityChange: (updater) => {
      const nextState =
        typeof updater === "function" ? updater(columnVisibility) : updater
      setColumnVisibility(nextState)
      persistPrefs({ dashboard_column_visibility: nextState })
    },
    onPaginationChange: (updater) => {
      const next =
        typeof updater === "function" ? updater(pagination) : updater
      sessionPageIndex = next.pageIndex
      setPagination(next)
      if (next.pageSize !== pagination.pageSize) {
        persistPrefs({ dashboard_page_size: next.pageSize })
      }
    },
    state: { sorting, columnFilters, columnVisibility, pagination },
    // A streamer going live/offline or having an option toggled replaces the
    // `data` array; without this the page index would snap back to 0, bouncing
    // the user off their current page whenever a row's state changes.
    autoResetPageIndex: false,
  })

  const pageCount = table.getPageCount()
  orderRef.current = table.getPrePaginatedRowModel().rows.map((r) => r.original)
  pageRef.current = table.getRowModel().rows.map((r) => r.original)

  // Bulk actions act on the selected rows the filters still show.
  const selectedRows = orderRef.current.filter((r) => selected.has(rowKey(r)))
  const selectionTagNames = new Map<string, string>()
  for (const r of selectedRows) for (const t of r.tags) selectionTagNames.set(t.name.toLowerCase(), t.name)
  const selectionTags = [...selectionTagNames.values()].sort(compareTagNames)
  const [bulkBusy, setBulkBusy] = React.useState(false)
  const [bulkError, setBulkError] = React.useState<string | null>(null)

  // Each action covers the selected rows it applies to: recording switches
  // only for monitored Streamers, as the Record column's switch does.
  const toEnable = selectedRows.filter((r) => !r.record)
  const toDisable = selectedRows.filter((r) => r.record && r.monitor)
  const toCancel = selectedRows.filter(isMoving)
  // With every Streamer selected, the daemon's all-at-once requests do it in
  // one write instead of one per Streamer.
  const everySelected = selectedRows.length === streamerList.length

  // runBulk runs `one` for each row in turn, or `all` once, and reports how
  // many rows failed. Each request rewrites the Streamer list, so they go one
  // at a time.
  async function runBulk(
    verb: string,
    rows: DashboardRow[],
    one: (r: DashboardRow) => Promise<unknown>,
    all?: () => Promise<unknown>,
  ) {
    setBulkBusy(true)
    setBulkError(null)
    let failed = 0
    let firstError = ""
    const note = (e: unknown) => {
      failed++
      firstError ||= e instanceof Error ? e.message : String(e)
    }
    try {
      if (all) {
        await all().catch(note)
      } else {
        for (const r of rows) await one(r).catch(note)
      }
    } finally {
      setBulkBusy(false)
    }
    if (failed > 0) {
      setBulkError(
        all || rows.length === 1
          ? `Couldn't ${verb}: ${firstError}`
          : `Couldn't ${verb} ${failed} of ${rows.length}: ${firstError}`,
      )
    }
  }

  function bulkAssign(add: string[], remove: string[]) {
    const ref = (r: DashboardRow) => ({ platform: r.platform, username: r.username })
    return runBulk(
      add.length > 0 ? "add the tag" : "remove the tag",
      selectedRows,
      (r) => client.assignTags([ref(r)], add, remove),
      () => client.assignTags(selectedRows.map(ref), add, remove),
    )
  }

  function bulkEnable() {
    return runBulk(
      "enable",
      toEnable,
      (r) => client.enableStreamer(refPayload(r)),
      everySelected ? () => client.enableAllStreamers() : undefined,
    )
  }

  function bulkDisable() {
    return runBulk(
      "disable",
      toDisable,
      (r) => client.disableStreamer(refPayload(r)),
      everySelected ? () => client.disableAllStreamers() : undefined,
    )
  }

  async function bulkRemove() {
    setConfirmRemoveOpen(false)
    const rows = selectedRows
    await runBulk(
      "remove",
      rows,
      (r) => client.removeStreamer(refPayload(r)),
      everySelected ? () => client.removeAllStreamers() : undefined,
    )
    setSelected(new Set())
  }

  async function confirmCancelMoves() {
    const target = cancelMoveTarget
    setCancelMoveTarget(null)
    if (!target) return
    if (target === "selected") {
      await runBulk("cancel the move", toCancel, (r) =>
        client.cancelMoves({ platform: r.platform, username: r.username }),
      )
      return
    }
    await client.cancelMoves({ platform: target.platform, username: target.username })
  }

  function changeTagFilter(f: TagFilterValue) {
    setTagFilter(f)
    table.setPageIndex(0)
  }
  // A Tag chip shows every Streamer with that Tag: it replaces the search and
  // platform as well as the Tag filter.
  tagClickRef.current = (name) => {
    clearFilters()
    changeTagFilter({ tags: [name], untagged: false })
  }

  // Removing streamers can leave the current page past the end (see
  // autoResetPageIndex), so step back to the last page that still has rows.
  React.useEffect(() => {
    if (pagination.pageIndex > 0 && pagination.pageIndex >= pageCount) {
      table.setPageIndex(Math.max(0, pageCount - 1))
    }
  }, [pagination.pageIndex, pageCount, table])

  // A new page size keeps the first row on screen rather than jumping back to
  // page one.
  function changePageSize(pageSize: number) {
    const firstRow = pagination.pageIndex * pagination.pageSize
    table.setPagination({
      pageIndex: Math.floor(firstRow / pageSize),
      pageSize,
    })
  }

  const usernameFilter =
    (table.getColumn("username")?.getFilterValue() as string) ?? ""
  const platformFilter =
    (table.getColumn("platform")?.getFilterValue() as string) ?? "all"

  // Narrowing the rows can leave the current page past the end of the result
  // set (autoResetPageIndex is off so row-state churn doesn't bounce the user),
  // so every filter change goes back to page one.
  function applyFilter(columnId: string, value: string | undefined) {
    table.getColumn(columnId)?.setFilterValue(value)
    table.setPageIndex(0)
  }

  // The search box's clear button drops the platform too, matching the VOD
  // Archive: the two are usually set together, and clearing only half of it
  // leaves the table narrowed by a filter the user just tried to drop.
  function clearFilters() {
    table.getColumn("username")?.setFilterValue("")
    table.getColumn("platform")?.setFilterValue(undefined)
    table.setPageIndex(0)
  }

  // A card's username jumps the table to that streamer, selecting its platform
  // too so the dropdown names what the table is showing — and so a platform
  // left on some other value can't leave the jump showing an empty table. The
  // same click again (empty username) drops both, as the clear button does.
  function jumpToUsername(username: string, platform: string) {
    table.getColumn("platform")?.setFilterValue(username ? platform : undefined)
    applyFilter("username", username)
  }

  return (
    <>
      <ConnectionBanner />
      <UpdateRequiredBanner />
      <ServiceBanner />
      <RegistrationBanner />
      <ErrorReportsBanner />
      <HEVCPlaybackBanner />
      {!disabled && streamerList.length === 0 && <DashboardEmpty />}
      {!disabled && streamerList.length > 0 && (
        <>
          {/* max-w-table is the app-wide table ceiling (see index.css); the
              cards, toolbar and pagination share it so they stay flush with
              the table's edges. */}
          <div className="mx-auto flex w-full max-w-table flex-col overflow-y-auto px-4 text-sm">
            <JobCards
              streamers={streamerList}
              usernameFilter={usernameFilter}
              onUsernameClick={jumpToUsername}
            />
            <div className="flex flex-wrap items-center gap-2 py-4">
              <InputGroup className="max-w-50">
                <InputGroupInput
                  placeholder="Search streamers..."
                  value={usernameFilter}
                  onChange={(event) =>
                    applyFilter("username", event.target.value)
                  }
                />
                {usernameFilter && (
                  <InputGroupAddon align="inline-end">
                    <InputGroupButton
                      size="icon-xs"
                      aria-label="Clear filters"
                      onClick={clearFilters}
                    >
                      <X />
                    </InputGroupButton>
                  </InputGroupAddon>
                )}
              </InputGroup>
              <Select
                value={platformFilter}
                onValueChange={(value) =>
                  applyFilter(
                    "platform",
                    !value || value === "all" ? undefined : value,
                  )
                }
              >
                <SelectTrigger className="w-36">
                  <SelectValue placeholder="Platform">
                    {(value: string | null) =>
                      !value || value === "all"
                        ? "All platforms"
                        : platformDisplayName(value)
                    }
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">All platforms</SelectItem>
                  {platforms.map((p) => (
                    <SelectItem key={p} value={p}>
                      {platformDisplayName(p)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {tagsSupported && (
                <TagFilter
                  value={tagFilter}
                  onChange={changeTagFilter}
                  counts={tagCounts.counts}
                  untaggedCount={tagCounts.untagged}
                />
              )}
              <div className="ml-auto flex items-center space-x-2">
                <DropdownMenu>
                  <DropdownMenuTrigger
                    render={
                      <Button variant="outline" className="ml-auto">
                        Columns <ChevronDown />
                      </Button>
                    }
                  />
                  <DropdownMenuContent align="end">
                    {table
                      .getAllColumns()
                      .filter((column) => column.getCanHide())
                      .map((column) => (
                        <DropdownMenuCheckboxItem
                          key={column.id}
                          className="capitalize"
                          checked={column.getIsVisible()}
                          onCheckedChange={(value) =>
                            column.toggleVisibility(!!value)
                          }
                        >
                          {columnTitleForId(column.id)}
                        </DropdownMenuCheckboxItem>
                      ))}
                  </DropdownMenuContent>
                </DropdownMenu>

                <AddStreamer disabled={disabled} defaultTags={tagFilter.tags} />

                <AlertDialog
                  open={confirmRemoveOpen}
                  onOpenChange={setConfirmRemoveOpen}
                >
                  <AlertDialogContent>
                    <AlertDialogHeader>
                      <AlertDialogTitle>
                        {selectedRows.length === 1
                          ? "Remove streamer?"
                          : `Remove ${selectedRows.length} streamers?`}
                      </AlertDialogTitle>
                      <AlertDialogDescription>
                        {selectedRows.length === 1 ? (
                          <>
                            This will stop recording{" "}
                            <bdi>{streamerLabel(selectedRows[0])}</bdi>. Are you sure?
                          </>
                        ) : (
                          `This will stop recording ${selectedRows.length} streamers. Are you sure?`
                        )}
                      </AlertDialogDescription>
                    </AlertDialogHeader>
                    <AlertDialogFooter>
                      <AlertDialogCancel>Cancel</AlertDialogCancel>
                      <AlertDialogAction
                        onClick={() => void bulkRemove()}
                        className="bg-destructive"
                      >
                        Yes, remove
                      </AlertDialogAction>
                    </AlertDialogFooter>
                  </AlertDialogContent>
                </AlertDialog>

                <AlertDialog
                  open={cancelMoveTarget !== null}
                  onOpenChange={(open) => {
                    if (!open) setCancelMoveTarget(null)
                  }}
                >
                  <AlertDialogContent>
                    <AlertDialogHeader>
                      <AlertDialogTitle>
                        {cancelMoveTarget === "selected"
                          ? toCancel.length === 1
                            ? `Cancel move for ${toCancel[0].username}?`
                            : `Cancel moves for ${toCancel.length} streamers?`
                          : `Cancel move for ${cancelMoveTarget?.username ?? ""}?`}
                      </AlertDialogTitle>
                      <AlertDialogDescription>
                        Stop automatically moving their recordings to the archive 
                        folder. You'll need to manually transfer any partially-moved 
                        files yourself.
                      </AlertDialogDescription>
                    </AlertDialogHeader>
                    <AlertDialogFooter>
                      <AlertDialogCancel>Keep moving</AlertDialogCancel>
                      <AlertDialogAction
                        onClick={confirmCancelMoves}
                        className="bg-destructive"
                      >
                        Yes, cancel
                      </AlertDialogAction>
                    </AlertDialogFooter>
                  </AlertDialogContent>
                </AlertDialog>
              </div>
            </div>
            {selectedRows.length > 0 && (
              <div className="mb-2 flex flex-wrap items-center gap-2 rounded-md border bg-muted/40 px-3 py-2 text-sm">
                <span className="font-medium tabular-nums">{selectedRows.length} selected</span>
                {selectedRows.length < orderRef.current.length && (
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => setSelected(new Set(orderRef.current.map(rowKey)))}
                  >
                    Select all {orderRef.current.length}
                  </Button>
                )}
                <Button size="sm" variant="ghost" onClick={() => setSelected(new Set())}>
                  Clear
                </Button>
                {tagsSupported && (
                  <>
                    <TagMenu
                      selected={[]}
                      closeOnPick
                      onToggle={(name) => void bulkAssign([name], [])}
                      trigger={
                        <Button size="sm" variant="outline" disabled={bulkBusy}>
                          <TagIcon className="h-4 w-4" />
                          Add tag
                        </Button>
                      }
                    />
                    <TagMenu
                      selected={[]}
                      closeOnPick
                      only={selectionTags}
                      onToggle={(name) => void bulkAssign([], [name])}
                      trigger={
                        <Button size="sm" variant="outline" disabled={bulkBusy || selectionTags.length === 0}>
                          <X className="h-4 w-4" />
                          Remove tag
                        </Button>
                      }
                    />
                  </>
                )}
                <Button
                  size="sm"
                  variant="outline"
                  disabled={bulkBusy || toEnable.length === 0}
                  onClick={() => void bulkEnable()}
                >
                  <CirclePlay className="h-4 w-4" />
                  Enable
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={bulkBusy || toDisable.length === 0}
                  onClick={() => void bulkDisable()}
                >
                  <CircleSlash className="h-4 w-4" />
                  Disable
                </Button>
                {toCancel.length > 0 && (
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={bulkBusy}
                    onClick={() => setCancelMoveTarget("selected")}
                  >
                    <CircleSlash className="h-4 w-4" />
                    Cancel moves
                  </Button>
                )}
                <Button
                  size="sm"
                  variant="destructive"
                  disabled={bulkBusy}
                  onClick={() => setConfirmRemoveOpen(true)}
                >
                  <Trash2 className="h-4 w-4" />
                  Remove
                </Button>
                {bulkError && <span className="text-destructive">{bulkError}</span>}
              </div>
            )}
            <div className="rounded-md border">
              <Table>
                <TableHeader>
                  {table.getHeaderGroups().map((headerGroup) => (
                    <TableRow key={headerGroup.id}>
                      {headerGroup.headers.map((header) => (
                        <TableHead key={header.id}>
                          {header.isPlaceholder
                            ? null
                            : flexRender(
                                header.column.columnDef.header,
                                header.getContext(),
                              )}
                        </TableHead>
                      ))}
                    </TableRow>
                  ))}
                </TableHeader>
                <TableBody>
                  {table.getRowModel().rows?.length ? (
                    table.getRowModel().rows.map((row) => (
                      <TableRow key={`${row.original.platform}/${row.original.username}`}>
                        {row.getVisibleCells().map((cell) => (
                          <TableCell
                            key={cell.id}
                            className={cell.column.columnDef.meta?.cellClassName}
                          >
                            {flexRender(
                              cell.column.columnDef.cell,
                              cell.getContext(),
                            )}
                          </TableCell>
                        ))}
                      </TableRow>
                    ))
                  ) : (
                    <TableRow>
                      <TableCell
                        colSpan={columns.length}
                        className="h-24 text-center text-muted-foreground"
                      >
                        {disabled
                          ? "Not connected to daemon"
                          : rows.length > 0
                            ? "No streamers match the filters."
                            : "No streamers"}
                      </TableCell>
                    </TableRow>
                  )}
                </TableBody>
              </Table>
            </div>

            <TablePagination
              pageIndex={pagination.pageIndex}
              pageCount={pageCount}
              pageSize={pagination.pageSize}
              rowCount={table.getRowCount()}
              totalCount={rows.length}
              noun="streamer"
              onPageChange={(pageIndex) => table.setPageIndex(pageIndex)}
              onPageSizeChange={changePageSize}
            />
          </div>

          <StreamerOptionsDialog
            streamer={optionsStreamer}
            open={optionsOpen}
            onOpenChange={setOptionsOpen}
          />
        </>
      )}
    </>
  )
}

export default Dashboard
