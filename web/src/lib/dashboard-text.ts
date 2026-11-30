/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import {
  decodeHtmlEntities,
  extractAnnouncementPlainText,
} from '@/lib/dashboard-text/html-entities'
import {
  extractChineseAnnouncementContent,
  isTranslationNotReadyMarker,
  stripTranslationNotReadyMarkers,
  TRANSLATION_NOT_READY_MARKERS,
} from '@/lib/dashboard-text/translation-markers'

export {
  decodeHtmlEntities,
  extractAnnouncementPlainText,
  extractChineseAnnouncementContent,
  isTranslationNotReadyMarker,
  stripTranslationNotReadyMarkers,
  TRANSLATION_NOT_READY_MARKERS,
}

const NON_TEXT_NOTIFICATION_SOURCES = new Set([
  'channel_watcher',
  'ticket_notice',
])
const HAN_CHAR_REGEX = /\p{Script=Han}/u
const ASCII_LATIN_REGEX = /[A-Za-z]/
const ASCII_ENGLISH_WORD_RE = /^[A-Za-z][A-Za-z'’-]*$/

export interface LocalizedAnnouncementFields {
  id?: number | string
  title?: string
  title_en?: string
  title_translation_status?: string
  content?: string
  content_en?: string
  english?: string
  source?: string
  translation_status?: string
  translation_notice?: string
  content_format?: string
  extra?: string
  human_edited?: boolean
  machine_translated?: boolean
}

function isEnglishLanguage(language?: string): boolean {
  return !(language ?? '').toLowerCase().startsWith('zh')
}

function isNonTextNotification(item: LocalizedAnnouncementFields): boolean {
  const rawSource = item.source?.trim().toLowerCase() ?? ''
  if (NON_TEXT_NOTIFICATION_SOURCES.has(rawSource)) {
    return true
  }
  const idStr = item.id !== undefined && item.id !== null ? String(item.id) : ''
  return idStr.startsWith('watcher:') || idStr.startsWith('ticket-notice:')
}

function titleHasBilingualEnglish(title: string): boolean {
  const sepIndex = title.indexOf(' / ')
  if (sepIndex < 0) return false
  const after = title.slice(sepIndex + 3).trim()
  return (
    after !== '' &&
    !HAN_CHAR_REGEX.test(after) &&
    ASCII_LATIN_REGEX.test(after) &&
    !isTranslationNotReadyMarker(after)
  )
}

function contentHasStandaloneEnglishParagraph(content: string): boolean {
  const plain = extractAnnouncementPlainText(content)
    .replaceAll('\r\n', '\n')
    .replaceAll('\r', '\n')
  if (!plain) return false
  for (const rawParagraph of plain.split(/\n{2,}/)) {
    const paragraph = rawParagraph.trim()
    if (
      !paragraph ||
      HAN_CHAR_REGEX.test(paragraph) ||
      isTranslationNotReadyMarker(paragraph)
    ) {
      continue
    }
    let englishWords = 0
    for (const token of paragraph.split(/\s+/)) {
      const cleaned = token.replaceAll(/^[^A-Za-z]+|[^A-Za-z'’-]+$/g, '')
      if (cleaned.length >= 2 && ASCII_ENGLISH_WORD_RE.test(cleaned)) {
        englishWords += 1
        if (englishWords >= 2) {
          return true
        }
      }
    }
  }
  return false
}

function resolveChineseSourceText(
  item: LocalizedAnnouncementFields,
  rawContent: string
): string {
  const rawSource = item.source?.trim() ?? ''
  if (!rawSource) return ''
  if (isNonTextNotification(item)) {
    return ''
  }
  const hasTranslationMeta =
    typeof item.translation_status === 'string' ||
    typeof item.content_en === 'string' ||
    typeof item.english === 'string'
  if (!hasTranslationMeta) {
    return ''
  }
  const cleanedSource = stripTranslationNotReadyMarkers(rawSource)
  if (!cleanedSource) return ''
  const rawPlain = extractAnnouncementPlainText(rawContent)
  const srcPlain = extractAnnouncementPlainText(cleanedSource)
  if (rawPlain && srcPlain && !rawPlain.includes(srcPlain)) {
    return ''
  }
  return cleanedSource
}

export function resolveLocalizedAnnouncement(
  item: LocalizedAnnouncementFields | null | undefined,
  language?: string
): {
  title: string
  content: string
  extra: string
  translationNotReady: boolean
  humanEdited: boolean
  machineTranslated: boolean
} {
  if (!item) {
    return {
      title: '',
      content: '',
      extra: '',
      translationNotReady: false,
      humanEdited: false,
      machineTranslated: false,
    }
  }
  const isEnglish = isEnglishLanguage(language)
  const titleZh = item.title?.trim() ?? ''
  const rawTitleEn = item.title_en?.trim() ?? ''
  const titleHasNotReadyMarker = isTranslationNotReadyMarker(rawTitleEn)
  const titleEn = titleHasNotReadyMarker ? '' : rawTitleEn
  const title = isEnglish ? titleEn || titleZh : titleZh || titleEn

  const rawContent = item.content?.trim() ?? ''
  const rawContentEn = item.content_en?.trim() || item.english?.trim() || ''
  const contentEnHasNotReadyMarker = isTranslationNotReadyMarker(rawContentEn)
  const contentEn = contentEnHasNotReadyMarker ? '' : rawContentEn
  const rawContentNormalized = rawContent
    .replaceAll('\r\n', '\n')
    .replaceAll('\r', '\n')
  const contentHadNotReadyMarker =
    rawContentNormalized !== '' &&
    stripTranslationNotReadyMarkers(rawContentNormalized) !==
      rawContentNormalized
  const extractedChinese = extractChineseAnnouncementContent(
    rawContent,
    contentEn
  )
  const sourceChinese = resolveChineseSourceText(item, rawContent)
  const chineseContent =
    sourceChinese &&
    (contentEn !== '' ||
      extractedChinese !== rawContent ||
      extractAnnouncementPlainText(rawContent).startsWith(
        extractAnnouncementPlainText(sourceChinese)
      ))
      ? sourceChinese
      : extractedChinese

  const content = isEnglish ? contentEn || chineseContent : chineseContent

  const translationStatus = item.translation_status?.trim().toLowerCase() ?? ''
  const hasUnreadyStatus =
    translationStatus !== '' && translationStatus !== 'ready'
  const titleTranslationStatus =
    item.title_translation_status?.trim().toLowerCase() ?? ''
  const hasUnreadyTitleStatus =
    titleTranslationStatus !== '' && titleTranslationStatus !== 'ready'
  const hasNotReadyNotice =
    (item.translation_notice?.trim() ?? '') !== '' ||
    isTranslationNotReadyMarker(item.translation_notice)
  const titleHasChinese =
    titleZh !== '' &&
    HAN_CHAR_REGEX.test(titleZh) &&
    !titleHasBilingualEnglish(titleZh)
  const titleNotReady =
    titleEn === '' &&
    (titleHasNotReadyMarker ||
      hasUnreadyTitleStatus ||
      (!isNonTextNotification(item) &&
        titleHasChinese &&
        titleTranslationStatus !== 'ready'))
  const chinesePlain = extractAnnouncementPlainText(chineseContent)
  const contentHasChinese =
    chinesePlain !== '' &&
    HAN_CHAR_REGEX.test(chinesePlain) &&
    !contentHasStandaloneEnglishParagraph(chineseContent)
  const contentNotReady =
    contentEn === '' &&
    (contentEnHasNotReadyMarker ||
      contentHadNotReadyMarker ||
      (!isNonTextNotification(item) &&
        contentHasChinese &&
        translationStatus !== 'ready'))
  const translationNotReady =
    isEnglish &&
    (titleNotReady ||
      contentNotReady ||
      hasUnreadyStatus ||
      hasNotReadyNotice)

  const humanEdited = item.human_edited === true
  const hasTranslatedEnglish =
    (contentEn !== '' || titleEn !== '') &&
    (translationStatus === 'ready' ||
      titleTranslationStatus === 'ready' ||
      item.human_edited === false ||
      HAN_CHAR_REGEX.test(titleZh) ||
      HAN_CHAR_REGEX.test(chinesePlain))
  const machineTranslated =
    isEnglish &&
    !translationNotReady &&
    !humanEdited &&
    (item.machine_translated === true ||
      (item.machine_translated !== false && hasTranslatedEnglish))

  const rawExtra = item.extra?.trim() ?? ''
  const bilingualTitle = titleZh && titleEn ? `${titleZh} / ${titleEn}` : ''
  const isDuplicateTitleExtra =
    rawExtra !== '' &&
    (rawExtra === title ||
      rawExtra === titleZh ||
      rawExtra === titleEn ||
      (bilingualTitle !== '' && rawExtra === bilingualTitle))
  const extra = isDuplicateTitleExtra ? '' : rawExtra

  return {
    title,
    content,
    extra,
    translationNotReady,
    humanEdited,
    machineTranslated,
  }
}

/**
 * Get plain text preview (strip HTML tags and Markdown formatting,
 * decode HTML entities, and keep paragraph separation)
 */
export function getPreviewText(
  content: string,
  maxLength: number = 60
): string {
  if (!content) return ''
  const plainText = extractAnnouncementPlainText(content)
  const chars = [...plainText]
  return chars.length > maxLength
    ? `${chars.slice(0, maxLength).join('').trimEnd()}...`
    : plainText
}
