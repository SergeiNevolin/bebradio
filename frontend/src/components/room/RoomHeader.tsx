import { Link } from 'react-router-dom'
import type { RoomState } from '../../types'
import { CheckIcon, LockIcon, RadioIcon } from '../player/icons'
import styles from '../../pages/Room.module.css'

interface RoomHeaderProps {
  room: RoomState
  roomId: string
  isOwner: boolean
  copied: boolean
  onCopyCode: () => void
  onShare: () => void
  onOpenSettings: () => void
  /** Мобильная кнопка «назад»: список комнат или потоков. */
  backTo?: string
  backLabel?: string
}

function BackIcon() {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M19 12H5M11 18l-6-6 6-6" />
    </svg>
  )
}

function ShareIcon() {
  return (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="18" cy="5" r="3" />
      <circle cx="6" cy="12" r="3" />
      <circle cx="18" cy="19" r="3" />
      <path d="m8.6 13.5 6.8 4M15.4 6.5l-6.8 4" />
    </svg>
  )
}

function SettingsIcon() {
  return (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="12" cy="12" r="3" />
      <path d="M19.4 15a1.7 1.7 0 0 0 .34 1.88l.06.06-2.83 2.83-.06-.06A1.7 1.7 0 0 0 15 19.4a1.7 1.7 0 0 0-1 .6 1.7 1.7 0 0 0-.4 1.1V21h-4v-.08A1.7 1.7 0 0 0 8.55 19.4a1.7 1.7 0 0 0-1.88.34l-.06.06-2.83-2.83.06-.06A1.7 1.7 0 0 0 4.2 15a1.7 1.7 0 0 0-.6-1 1.7 1.7 0 0 0-1.1-.4H2.4v-4h.08A1.7 1.7 0 0 0 4.2 8.55a1.7 1.7 0 0 0-.34-1.88l-.06-.06 2.83-2.83.06.06A1.7 1.7 0 0 0 8.55 4.2a1.7 1.7 0 0 0 1-.6 1.7 1.7 0 0 0 .4-1.1V2.4h4v.08A1.7 1.7 0 0 0 15 4.2a1.7 1.7 0 0 0 1.88-.34l.06-.06 2.83 2.83-.06.06A1.7 1.7 0 0 0 19.4 8.55c.12.36.34.7.6 1 .3.28.69.42 1.1.4h.08v4h-.08A1.7 1.7 0 0 0 19.4 15Z" />
    </svg>
  )
}

export default function RoomHeader({
  room,
  roomId,
  isOwner,
  copied,
  onCopyCode,
  onShare,
  onOpenSettings,
  backTo,
  backLabel = 'Назад к комнатам',
}: RoomHeaderProps) {
  return (
    <header className={styles.roomHeader}>
      <div className={styles.roomHeaderLeft}>
        {backTo && (
          <Link to={backTo} className={styles.roomBack} aria-label={backLabel} title={backLabel}>
            <BackIcon />
          </Link>
        )}
        <div className={styles.roomTitleGroup}>
          <h1 className={styles.roomTitle}>
            {room?.has_password && <span title="Password protected"><LockIcon size={18} /></span>}
            {room?.name || 'Room'}
          </h1>
          <div className={styles.roomMeta}>
            <span className={styles.roomStatus}>
              <span className={styles.statusDot} />
              {room?.user_count || 0} listening
            </span>
            {room?.auto_radio && (
              <>
                <span className={styles.roomDivider}>·</span>
                {room?.radio_searching ? (
                  <span className="radio-badge is-searching" title="Auto-radio is finding related tracks">
                    <span className="radio-spinner" aria-hidden="true" />
                    Finding tracks…
                  </span>
                ) : (
                  <span className="radio-badge" title="Auto-radio keeps the queue full"><RadioIcon size={14} /> Radio</span>
                )}
              </>
            )}
            <span className={styles.roomDivider}>·</span>
            <button
              type="button"
              className={styles.roomCodeBtn}
              onClick={onCopyCode}
              title={copied ? 'Copied!' : 'Click to copy room code'}
            >
              {copied ? <><CheckIcon size={12} /> Copied</> : roomId}
            </button>
          </div>
        </div>
      </div>
      <div className={styles.roomHeaderRight}>
        <button type="button" className="btn btn-ghost btn-sm" onClick={onShare} title="Share room" aria-label="Share">
          <span className={styles.roomActionIcon} aria-hidden="true"><ShareIcon /></span>
          <span className={styles.roomActionLabel}>Share</span>
        </button>
        {isOwner && (
          <button type="button" className="btn btn-ghost btn-sm" onClick={onOpenSettings} title="Room settings" aria-label="Settings">
            <span className={styles.roomActionIcon} aria-hidden="true"><SettingsIcon /></span>
            <span className={styles.roomActionLabel}>Settings</span>
          </button>
        )}
      </div>
    </header>
  )
}
