import { useState, useRef, useEffect, useCallback, memo } from 'react'
import { useToast } from '../../context/ToastContext'
import { api } from '../../lib/api'
import { formatTime as formatDuration } from '../../lib/format'
import TrackArt from '../media/TrackArt'
import { ChevronDownIcon, ChevronUpIcon } from '../player/icons'
import type { Track } from '../../types'
import styles from './AddTrack.module.css'

interface SearchHit {
  id: string
  title: string
  artist: string
  thumbnail: string
  duration: number
  url: string
  source?: string
}

// Filters over the single unified result list. To add a source: extend
// ExternalSource, add a FILTERS entry and fetch it in runSearch; URL-resolved
// providers need no extra enqueue payload — the backend detects their hosts.
type ExternalSource = 'youtube' | 'soundcloud' | 'zvuk'
type SearchFilter = 'all' | ExternalSource | 'bebradio'

const SEARCH_SOURCES: ExternalSource[] = ['youtube', 'soundcloud', 'zvuk']

const FILTERS: Array<{ id: SearchFilter; label: string }> = [
  { id: 'all', label: 'All' },
  { id: 'youtube', label: 'YouTube' },
  { id: 'soundcloud', label: 'SoundCloud' },
  { id: 'zvuk', label: 'Звук' },
  { id: 'bebradio', label: 'bebradio' },
]

interface UnifiedResult {
  key: string
  kind: ExternalSource | 'mashup'
  id: string
  title: string
  artist: string
  thumbnail: string
  duration: number
  /** External URL to enqueue; '' for library rows (enqueued by id). */
  url: string
  ready: boolean
  /** Mashup processing state for the meta line; '' when ready. */
  statusNote: string
}

interface AddTrackProps {
  onAdd: (url: string) => Promise<{ success: boolean; error?: string }>
  /** Add a library track (mashup today) by id. Absent → no bebradio filter. */
  onAddById?: (trackId: string) => Promise<{ success: boolean; error?: string }>
  /** На телефоне панель поиска свёрнута в компактную кнопку, чтобы плеер был виден сразу. */
  collapsibleOnMobile?: boolean
}

function isUrl(text: string): boolean {
  return /^https?:\/\//.test(text.trim())
}

const SOURCE_LABELS: Record<UnifiedResult['kind'], string> = {
  youtube: 'YouTube',
  soundcloud: 'SoundCloud',
  zvuk: 'Звук',
  mashup: 'bebradio',
}

function toSourceRow(r: SearchHit, source: ExternalSource): UnifiedResult {
  return {
    key: `${source}:${r.id}`,
    kind: source,
    id: r.id,
    title: r.title,
    artist: r.artist,
    thumbnail: r.thumbnail,
    duration: r.duration,
    url: r.url,
    ready: true,
    statusNote: '',
  }
}

function toMashupRow(m: Track): UnifiedResult {
  return {
    key: `m:${m.id}`,
    kind: 'mashup',
    id: m.id,
    title: m.title,
    artist: m.artist || 'Unknown artist',
    thumbnail: m.thumbnail,
    duration: m.duration,
    url: '',
    ready: m.status === 'ready',
    statusNote: m.status === 'ready' ? '' : m.status,
  }
}

function AddTrack({ onAdd, onAddById, collapsibleOnMobile = false }: AddTrackProps) {
  const [query, setQuery] = useState('')
  const [mobileOpen, setMobileOpen] = useState(false)
  const [filter, setFilter] = useState<SearchFilter>('all')
  const [sourceResults, setSourceResults] = useState<Record<ExternalSource, UnifiedResult[]>>({
    youtube: [],
    soundcloud: [],
    zvuk: [],
  })
  const [mashups, setMashups] = useState<UnifiedResult[]>([])
  const [searching, setSearching] = useState(false)
  const [searched, setSearched] = useState(false)
  const [adding, setAdding] = useState(false)
  const [showDropdown, setShowDropdown] = useState(false)
  const [activeIndex, setActiveIndex] = useState(-1)
  const dropdownRef = useRef<HTMLDivElement>(null)
  const inputRef = useRef<HTMLInputElement>(null)
  const searchTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const searchRef = useRef(0)
  const { showToast } = useToast()

  const externalResults = SEARCH_SOURCES.flatMap((source) => sourceResults[source])
  const visible =
    filter === 'all'
      ? [...externalResults, ...mashups]
      : filter === 'bebradio'
        ? mashups
        : sourceResults[filter]

  useEffect(() => {
    const handleClickOutside = (e: MouseEvent) => {
      if (dropdownRef.current && !dropdownRef.current.contains(e.target as Node)) {
        setShowDropdown(false)
      }
    }
    document.addEventListener('mousedown', handleClickOutside)
    return () => document.removeEventListener('mousedown', handleClickOutside)
  }, [])

  // All providers resolve independently: a slow lookup must not
  // hold back instant library hits (each completion re-renders on its own).
  const runSearch = useCallback((q: string) => {
    const trimmed = q.trim()
    if (!trimmed || isUrl(trimmed) || trimmed.length < 2) {
      setSourceResults({ youtube: [], soundcloud: [], zvuk: [] })
      setMashups([])
      setShowDropdown(false)
      setSearched(false)
      return
    }
    const reqId = ++searchRef.current
    setSearching(true)
    setSearched(false)
    setShowDropdown(true)
    setActiveIndex(-1)

    let pending = SEARCH_SOURCES.length + (onAddById ? 1 : 0)
    const settleOne = () => {
      if (reqId !== searchRef.current) return
      pending -= 1
      if (pending === 0) {
        setSearched(true)
        setSearching(false)
      }
    }

    SEARCH_SOURCES.forEach((source) => {
      api.searchTracks(trimmed, source).then(
        (hits) => {
          if (reqId === searchRef.current) {
            setSourceResults((prev) => ({
              ...prev,
              [source]: hits.map((hit) => toSourceRow(hit, source)),
            }))
          }
        },
        () => {
          if (reqId === searchRef.current) {
            setSourceResults((prev) => ({ ...prev, [source]: [] }))
          }
        },
      ).finally(settleOne)
    })

    if (onAddById) {
      api.listTracks(trimmed, 'recent', 8).then(
        (tracks) => {
          if (reqId === searchRef.current) setMashups(tracks.map(toMashupRow))
        },
        () => {
          if (reqId === searchRef.current) setMashups([])
        },
      ).finally(settleOne)
    }
  }, [onAddById])

  const handleQueryChange = (value: string) => {
    setQuery(value)
    setSearched(false)
    setActiveIndex(-1)
    if (searchTimer.current) clearTimeout(searchTimer.current)
    if (!isUrl(value) && value.trim().length > 1) {
      setSearching(true)
      setShowDropdown(true)
      searchTimer.current = setTimeout(() => runSearch(value), 400)
    } else {
      setSourceResults({ youtube: [], soundcloud: [], zvuk: [] })
      setMashups([])
      setShowDropdown(false)
      setSearching(false)
    }
  }

  const resetAfterAdd = () => {
    setQuery('')
    setSourceResults({ youtube: [], soundcloud: [], zvuk: [] })
    setMashups([])
    setShowDropdown(false)
    setSearched(false)
    setActiveIndex(-1)
  }

  const clearInput = () => {
    resetAfterAdd()
    inputRef.current?.focus()
  }

  const addTrack = async (url: string) => {
    setAdding(true)
    const res = await onAdd(url)
    if (res.success) {
      resetAfterAdd()
      showToast('Added!')
    } else {
      showToast(res.error || 'Failed to add track', 'error')
    }
    setAdding(false)
  }

  const addMashup = async (id: string) => {
    if (!onAddById || adding) return
    setAdding(true)
    const res = await onAddById(id)
    if (res.success) {
      resetAfterAdd()
      showToast('Added!')
    } else {
      showToast(res.error || 'Failed to add track', 'error')
    }
    setAdding(false)
  }

  const select = async (result: UnifiedResult) => {
    if (result.kind !== 'mashup') {
      setShowDropdown(false)
      setQuery(result.title)
      await addTrack(result.url)
    } else if (result.ready) {
      await addMashup(result.id)
    }
  }

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    const trimmed = query.trim()
    if (!trimmed || adding) return

    if (isUrl(trimmed)) {
      await addTrack(trimmed)
    } else if (activeIndex >= 0 && activeIndex < visible.length) {
      await select(visible[activeIndex])
    } else if (visible.length > 0) {
      await select(visible[0])
    } else {
      runSearch(trimmed)
    }
  }

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (!showDropdown) return

    if (e.key === 'Escape') {
      setShowDropdown(false)
      setActiveIndex(-1)
      return
    }

    if (!visible.length) return

    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActiveIndex((prev) => (prev < visible.length - 1 ? prev + 1 : 0))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActiveIndex((prev) => (prev > 0 ? prev - 1 : visible.length - 1))
    }
  }

  const applyFilter = (f: SearchFilter) => {
    setFilter(f)
    setActiveIndex(-1)
    // Chip clicks land outside the dropdown wrapper (which closes it), so
    // reopen it: the user is still mid-search.
    if (query.trim().length > 1) {
      setShowDropdown(true)
    }
  }

  const showNoResults =
    searched && !searching && visible.length === 0 && query.trim().length > 1 && !isUrl(query)

  return (
    <div className={`${styles.addTrack}${collapsibleOnMobile ? ` ${styles.collapsible}` : ''}`}>
      <div className={styles.addTrackHead}>
        <h3>Add Track</h3>
        {collapsibleOnMobile && (
          <button
            type="button"
            className={styles.mobileToggle}
            aria-expanded={mobileOpen}
            aria-controls="add-track-panel"
            onClick={() => setMobileOpen((open) => !open)}
          >
            {mobileOpen ? <ChevronUpIcon size={16} /> : <ChevronDownIcon size={16} />}
            {mobileOpen ? 'Hide' : 'Add track'}
          </button>
        )}
      </div>
      <div
        id="add-track-panel"
        className={`${styles.panel}${mobileOpen ? ` ${styles.panelOpen}` : ''}`}
      >
        <div className={styles.filterChips} role="group" aria-label="Search source filter">
          <span className={styles.filterLabel} aria-hidden="true">Filters</span>
          {FILTERS.filter((f) => f.id !== 'bebradio' || onAddById).map((f) => (
            <button
              key={f.id}
              type="button"
              aria-pressed={filter === f.id}
              className={`${styles.filterChip}${filter === f.id ? ` ${styles.filterChipActive}` : ''}`}
              onClick={() => applyFilter(f.id)}
            >
              {f.label}
            </button>
          ))}
        </div>
        <form className={styles.addTrackForm} onSubmit={handleSubmit}>
          <div className={styles.searchWrapper} ref={dropdownRef}>
            <button type="submit" className={styles.searchSubmit} aria-label="Submit track" disabled={adding}>
              +
            </button>
            <input
              ref={inputRef}
              type="search"
              placeholder="Search"
              autoComplete="off"
              autoCorrect="off"
              autoCapitalize="off"
              spellCheck={false}
              name="add_track_search"
              aria-label="Search"
              value={query}
              onChange={(e) => handleQueryChange(e.target.value)}
              onFocus={() => (visible.length > 0 || showNoResults || searching) && setShowDropdown(true)}
              onKeyDown={handleKeyDown}
              disabled={adding}
              className={adding ? styles.inputDisabled : ''}
            />
            {searching && <span className={styles.searchSpinner} />}
            {query && !adding && (
              <button type="button" className={styles.searchClear} onClick={clearInput}>
                ×
              </button>
            )}
            {showDropdown && (visible.length > 0 || showNoResults || searching) && (
              <div className={styles.searchDropdown}>
                {searching && visible.length === 0 && (
                  <div className={styles.searchLoading}>Searching...</div>
                )}
                {visible.map((r, i) => (
                  <div
                    key={r.key}
                    className={`${styles.searchResult}${i === activeIndex ? ` ${styles.searchResultActive}` : ''}`}
                    onClick={() => select(r)}
                    onMouseEnter={() => setActiveIndex(i)}
                  >
                    <TrackArt
                      id={r.id}
                      title={r.title}
                      thumbnail={r.thumbnail}
                      size={48}
                      height={36}
                      radius={4}
                      className={styles.searchResultThumb}
                    />
                    <div className={styles.searchResultInfo}>
                      <div className={styles.searchResultTitle}>{r.title}</div>
                      <div className={styles.searchResultMeta}>
                        {r.artist || 'Unknown artist'}
                        {r.duration > 0 && <> · {formatDuration(r.duration)}</>}
                        {r.statusNote && <> · {r.statusNote}…</>}
                      </div>
                    </div>
                    <span className={styles.resultBadge}>
                      {SOURCE_LABELS[r.kind]}
                    </span>
                    <button
                      type="button"
                      className="btn"
                      disabled={!r.ready || adding}
                      onClick={(e) => {
                        e.stopPropagation()
                        select(r)
                      }}
                    >
                      Add
                    </button>
                  </div>
                ))}
                {searching && visible.length > 0 && (
                  <div className={styles.searchLoading}>Searching more...</div>
                )}
                {showNoResults && (
                  <div className={styles.searchNoResults}>No results found</div>
                )}
              </div>
            )}
          </div>
        </form>
      </div>
    </div>
  )
}

export default memo(AddTrack)
