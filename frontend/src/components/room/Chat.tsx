import { useState, useRef, useEffect, memo } from 'react'
import styles from './Chat.module.css'
import Avatar from './Avatar'
import { useUserAvatars } from '../../hooks/useUserAvatars'
import { REACTIONS } from './Reactions'

export interface ChatMessage {
  id: string
  user_id: string
  username: string
  text: string
  created_at: number
}

interface ChatProps {
  messages: ChatMessage[]
  onSend: (text: string) => void
  currentUserId?: string
  onReact?: (emoji: string) => void
  // Opens the user's profile in a modal (provided by the room page). When
  // omitted, usernames render as plain text.
  onSelectUser?: (userId: string) => void
}

function Chat({ messages, onSend, currentUserId, onSelectUser, onReact }: ChatProps) {
  const [text, setText] = useState('')
  const [showReactions, setShowReactions] = useState(false)
  const listRef = useRef<HTMLDivElement>(null)
  const prevLen = useRef(messages.length)
  const avatars = useUserAvatars(messages.map((m) => m.user_id))

  useEffect(() => {
    // Прокручиваем только список сообщений, а не всю страницу: иначе на
    // телефоне после загрузки истории экран сам прыгал вниз к чату.
    if (messages.length > prevLen.current && listRef.current) {
      listRef.current.scrollTop = listRef.current.scrollHeight
    }
    prevLen.current = messages.length
  }, [messages.length])

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault()
    const trimmed = text.trim()
    if (!trimmed) return
    onSend(trimmed)
    setText('')
  }

  return (
    <div className={styles.chat}>
      <div className={styles.chatHeader}>Chat</div>
      <div className={styles.chatMessages} ref={listRef}>
        {messages.length === 0 && (
          <div className={styles.chatEmpty}>No messages yet</div>
        )}
        {messages.map((msg) => {
          const own = msg.user_id === currentUserId
          const clickable = !!msg.user_id && !!onSelectUser
          const avatar = <Avatar name={msg.username} src={avatars[msg.user_id]} size={28} />
          return (
            <div
              key={msg.id}
              className={`${styles.chatMessage} ${own ? styles.chatMessageOwn : ''}`}
            >
              <div className={styles.chatRow}>
                {clickable ? (
                  <button
                    type="button"
                    className={styles.chatAvatarBtn}
                    onClick={() => onSelectUser!(msg.user_id)}
                    aria-label={`Open ${msg.username}'s profile`}
                  >
                    {avatar}
                  </button>
                ) : (
                  avatar
                )}
                <div className={styles.chatBody}>
                  {clickable ? (
                    <button
                      type="button"
                      className={`${styles.chatUsername} profile-link`}
                      onClick={() => onSelectUser!(msg.user_id)}
                    >
                      {msg.username}
                    </button>
                  ) : (
                    <span className={styles.chatUsername}>{msg.username}</span>
                  )}
                  <span className={styles.chatText}>{msg.text}</span>
                </div>
              </div>
            </div>
          )
        })}
      </div>
      <form className={styles.chatInput} onSubmit={handleSubmit}>
        <input
          type="text"
          placeholder="Type a message..."
          autoComplete="off"
          autoCorrect="off"
          autoCapitalize="sentences"
          spellCheck={false}
          name="chat_message"
          value={text}
          onChange={(e) => setText(e.target.value)}
          maxLength={500}
        />
        {onReact && (
          <div className={styles.reactionPicker}>
            <button
              type="button"
              className={styles.reactionToggle}
              onClick={() => setShowReactions((visible) => !visible)}
              aria-label="Choose reaction"
              aria-expanded={showReactions}
            >
              <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <circle cx="12" cy="12" r="9" />
                <path d="M8 14.5c1 1.5 2.3 2.2 4 2.2s3-.7 4-2.2" />
                <circle cx="9" cy="9.5" r="1" fill="currentColor" stroke="none" />
                <circle cx="15" cy="9.5" r="1" fill="currentColor" stroke="none" />
              </svg>
            </button>
            {showReactions && (
              <div className={styles.reactionPopup}>
                {REACTIONS.map((emoji) => (
                  <button
                    key={emoji}
                    type="button"
                    className={styles.reactionOption}
                    onClick={() => {
                      onReact(emoji)
                      setShowReactions(false)
                    }}
                    aria-label={`React ${emoji}`}
                  >
                    {emoji}
                  </button>
                ))}
              </div>
            )}
          </div>
        )}
        <button type="submit" className="btn btn-sm" disabled={!text.trim()}>
          Send
        </button>
      </form>
    </div>
  )
}

export default memo(Chat)
