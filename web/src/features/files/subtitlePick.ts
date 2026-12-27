/**
 * 按浏览器语言挑默认字幕。只要主语言相同就算匹配（zh-CN 的浏览器接受 zh_TW 字幕），
 * 同一语言有多条时优先同一种书写（简/繁），再优先完整字幕而不是“强制”字幕。
 */
export interface PickTrack { index: number; language?: string; title?: string; forced?: boolean }

const ALIASES: Record<string, string> = { chi: 'zh', zho: 'zh', cmn: 'zh', yue: 'zh', eng: 'en' }

/** 字幕的主语言；原片没标语言时从标题里认中文和英文。 */
function primary(t: PickTrack): string {
  const code = (t.language ?? '').toLowerCase().split(/[-_]/)[0]
  if (code) return ALIASES[code] ?? code
  const title = t.title ?? ''
  if (/chinese|中文|中字|简体|繁[体體]|\bch[st]\b/i.test(title)) return 'zh'
  return /english/i.test(title) ? 'en' : ''
}

/** 中文的书写：hans 简体，hant 繁体，空串表示看不出来。 */
function script(tag: string, title = ''): '' | 'hans' | 'hant' {
  const s = `${tag} ${title}`.toLowerCase()
  if (/hant|[-_](tw|hk|mo)\b|traditional|繁|\bcht\b/.test(s)) return 'hant'
  if (/hans|[-_](cn|sg)\b|simplified|简|\bchs\b/.test(s)) return 'hans'
  return ''
}

/** 依次按浏览器的语言偏好查找，都没有时返回 undefined。 */
export function pickByLanguage<T extends PickTrack>(tracks: T[], languages: readonly string[]): T | undefined {
  for (const lang of languages) {
    const want = primary({ index: 0, language: lang })
    const wantScript = want === 'zh' ? script(lang) || 'hans' : ''
    const score = (t: T) => {
      const s = wantScript ? script(t.language ?? '', t.title) : ''
      return (s === wantScript ? 4 : s === '' ? 2 : 0) + (t.forced || /forced/i.test(t.title ?? '') ? 0 : 1)
    }
    const matches = tracks.filter((t) => primary(t) === want)
    if (matches.length) return matches.reduce((best, t) => (score(t) > score(best) ? t : best))
  }
  return undefined
}
