import { memo } from 'react'
import type { RoomListItem } from '../types'
import { tintForId, monoGlyph } from '../lib/mashupArt'
import { LockIcon, PlayIcon } from './player/icons'
import styles from './RoomCard.module.css'

interface RoomCardProps {
  room: RoomListItem
  onOpen: (roomId: string) => void
  /** `grid` — адаптивная карточка в сетке комнат на телефоне и планшете. */
  layout?: 'rail' | 'grid'
}

function RoomCard({ room, onOpen, layout = 'rail' }: RoomCardProps) {
  return (
    <button
      type="button"
      className={`${styles.card}${layout === 'grid' ? ` ${styles.cardGrid}` : ''}`}
      onClick={() => onOpen(room.id)}
      data-testid="room-card"
      data-room-id={room.id}
      aria-label={`Открыть комнату ${room.name}`}
    >
      <span className={styles.art} style={{ background: tintForId(room.id) }}>
        <span className={styles.glyph} aria-hidden="true">{monoGlyph(room.name)}</span>
        <span className={styles.badges}>
          {room.is_playing && <span className={styles.live}>Live</span>}
          {room.auto_radio && <span className={styles.station}>24/7</span>}
          {room.has_password && <span className={styles.lock} title="С паролем"><LockIcon size={12} /></span>}
        </span>
        <span className={styles.play} aria-hidden="true"><PlayIcon size={13} /></span>
      </span>
      <span className={styles.body}>
        <span className={styles.name} data-testid="room-card-name">{room.name}</span>
        <span className={styles.meta}>
          <span>{room.user_count} слушают</span>
          <span>{room.track_count ?? 0} треков</span>
        </span>
        <span className={styles.code} data-testid="room-card-code">{room.id}</span>
      </span>
    </button>
  )
}

export default memo(RoomCard)
