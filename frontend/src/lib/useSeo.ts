import { useEffect } from 'react'

interface SeoOptions {
  /** Полный <title> страницы. */
  title: string
  /** meta[name="description"] и og:description. */
  description?: string
  /** Абсолютный canonical URL и og:url. */
  canonical?: string
  /** Абсолютный og:image / twitter:image. */
  ogImage?: string | null
  /** JSON-LD объект ({ "@context": "https://schema.org", ... }). */
  jsonLd?: Record<string, unknown> | null
}

function upsertProperty(property: string, content: string): void {
  let el = document.querySelector<HTMLMetaElement>(`meta[property="${property}"]`)
  if (!el) {
    el = document.createElement('meta')
    el.setAttribute('property', property)
    document.head.appendChild(el)
  }
  el.content = content
}

function upsertName(name: string, content: string): void {
  let el = document.querySelector<HTMLMetaElement>(`meta[name="${name}"]`)
  if (!el) {
    el = document.createElement('meta')
    el.setAttribute('name', name)
    document.head.appendChild(el)
  }
  el.content = content
}

function ensureJsonLdScript(): HTMLScriptElement {
  let el = document.querySelector<HTMLScriptElement>('script[id="page-jsonld"]')
  if (!el) {
    el = document.createElement('script')
    el.id = 'page-jsonld'
    el.type = 'application/ld+json'
    document.head.appendChild(el)
  }
  return el
}

/**
 * Проставляет метаданные текущей страницы SPA: title, description, canonical,
 * og/twitter и JSON-LD, возвращая их к прежним значениям при уходе.
 * Роботы, исполняющие JS (Google, Яндекс), видят эти значения.
 */
export function useSeo({ title, description, canonical, ogImage, jsonLd }: SeoOptions) {
  useEffect(() => {
    const metaDescription = document.querySelector<HTMLMetaElement>('meta[name="description"]')
    const linkCanonical = document.querySelector<HTMLLinkElement>('link[rel="canonical"]')
    const ogTitle = document.querySelector<HTMLMetaElement>('meta[property="og:title"]')
    const ogDescription = document.querySelector<HTMLMetaElement>('meta[property="og:description"]')
    const ogUrl = document.querySelector<HTMLMetaElement>('meta[property="og:url"]')

    const prev = {
      title: document.title,
      description: metaDescription?.content,
      canonical: linkCanonical?.href,
      ogTitle: ogTitle?.content,
      ogDescription: ogDescription?.content,
      ogUrl: ogUrl?.content,
      ogImage: document.querySelector<HTMLMetaElement>('meta[property="og:image"]')?.content,
      twitterImage: document.querySelector<HTMLMetaElement>('meta[name="twitter:image"]')?.content,
      jsonLd: document.querySelector<HTMLScriptElement>('script[id="page-jsonld"]')?.textContent,
    }

    const ld = ensureJsonLdScript()

    document.title = title
    if (metaDescription && description) metaDescription.content = description
    if (linkCanonical && canonical) linkCanonical.href = canonical
    if (ogTitle) ogTitle.content = title
    if (ogDescription && description) ogDescription.content = description
    if (ogUrl && canonical) ogUrl.content = canonical

    if (ogImage) {
      upsertProperty('og:image', ogImage)
      upsertName('twitter:image', ogImage)
    }

    if (jsonLd) ld.textContent = JSON.stringify(jsonLd)
    else ld.textContent = ''

    return () => {
      document.title = prev.title
      if (metaDescription && prev.description !== undefined) metaDescription.content = prev.description
      if (linkCanonical && prev.canonical !== undefined) linkCanonical.href = prev.canonical
      if (ogTitle && prev.ogTitle !== undefined) ogTitle.content = prev.ogTitle
      if (ogDescription && prev.ogDescription !== undefined) ogDescription.content = prev.ogDescription
      if (ogUrl && prev.ogUrl !== undefined) ogUrl.content = prev.ogUrl
      const ogImageEl = document.querySelector<HTMLMetaElement>('meta[property="og:image"]')
      const twitterImageEl = document.querySelector<HTMLMetaElement>('meta[name="twitter:image"]')
      if (ogImageEl && prev.ogImage !== undefined) ogImageEl.content = prev.ogImage
      if (twitterImageEl && prev.twitterImage !== undefined) twitterImageEl.content = prev.twitterImage
      const ldEl = document.querySelector<HTMLScriptElement>('script[id="page-jsonld"]')
      if (ldEl && prev.jsonLd !== undefined) ldEl.textContent = prev.jsonLd ?? ''
    }
  }, [title, description, canonical, ogImage, jsonLd])
}
