export const MODEL_MODALITIES = ['text', 'image', 'file', 'audio', 'video'] as const

export type ModelModality = (typeof MODEL_MODALITIES)[number]

/** Bilingual [zh, en] display labels, to be rendered through copy(). */
export const MODALITY_LABEL: Record<ModelModality, [string, string]> = {
  text: ['文本', 'Text'],
  image: ['图像', 'Image'],
  file: ['文件', 'File'],
  audio: ['音频', 'Audio'],
  video: ['视频', 'Video']
}

/**
 * Normalize a possibly missing modalities list. Older backends do not return
 * the field; those models are treated as text-only.
 */
export function normalizeModalities(value: readonly string[] | undefined | null): ModelModality[] {
  const valid = (value ?? []).filter((item): item is ModelModality =>
    (MODEL_MODALITIES as readonly string[]).includes(item)
  )
  return valid.length > 0 ? [...valid] : ['text']
}
