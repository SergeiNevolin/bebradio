import KaraokeApp from '../karaoke/App'
import ErrorBoundary from '../karaoke/components/ErrorBoundary'
import { useKaraoke } from '../karaoke/store'
import { usePlayer } from '../context/PlayerContext'
import { useSeo } from '../lib/useSeo'
import '../karaoke/index.css'
import styles from './KaraokePage.module.css'

/**
 * Караоке — нативно внутри SPA bebradio (раньше было отдельным приложением
 * в iframe). Роут /karaoke, все запросы к karaoke-service — через единый
 * префикс /api/karaoke (см. lib/api.ts и nginx).
 * Общий плеер работает и здесь: он прячется (и ставит паузу) только на время
 * пения конкретной песни — флаг soundActive в karaoke store. Полоса под плеер
 * (.barClear) резервируется только пока его плашка реально видна, т.е. есть
 * текущий трек и песня не поётся, — иначе внизу оставалась бы пустая дыра.
 * Тема и акцент общие: их задаёт App.tsx (--bg/--primary), токены караоке
 * ссылаются на те же переменные (см. karaoke/index.css).
 */
export default function KaraokePage() {
  useSeo({
    title: 'Петь караоке онлайн — бесплатно в браузере — bebradio',
    description:
      'Петь караоке в интернете бесплатно: загрузите песню, вокал отделится автоматически, текст распознается сам. Пойте прямо в браузере, без установки.',
    canonical: 'https://bebradio.ru/karaoke',
    ogImage: 'https://bebradio.ru/cat-loud-sing.png',
    jsonLd: {
      '@context': 'https://schema.org',
      '@type': 'WebApplication',
      name: 'bebradio — караоке онлайн',
      url: 'https://bebradio.ru/karaoke',
      applicationCategory: 'EntertainmentApplication',
      operatingSystem: 'Web',
      inLanguage: 'ru-RU',
      isAccessibleForFree: true,
      description:
        'Бесплатное онлайн-караоке: загрузите песню, текст распознаётся автоматически, пойте прямо в браузере.'
    }
  })
  const karaokeActive = useKaraoke((s) => s.soundActive)
  const { player } = usePlayer()
  const reservePlayer = !!player.current && !karaokeActive

  return (
    <div className={`${styles.wrap} ${karaokeActive ? styles.wrapFull : ''}`}>
      <div className={`karaoke-root ${styles.root} ${reservePlayer ? styles.barClear : ''}`}>
        <ErrorBoundary>
          <KaraokeApp />
        </ErrorBoundary>
      </div>
    </div>
  )
}
