import { getFamilyLogoSource, isMonochromeLogoSource } from './familyLogoMetadata'

interface ModelFamilyLogoProps {
  family: string
  className?: string
  alt?: string
  /** Explicit asset path (e.g. from the manufacturer dictionary); overrides
   * the built-in family map while keeping dark-mode monochrome handling. */
  src?: string
}

export function ModelFamilyLogo({ family, className = '', alt = '', src }: ModelFamilyLogoProps) {
  const source = src || getFamilyLogoSource(family)

  if (!source) return null

  const monochrome = isMonochromeLogoSource(source)

  return (
    <img
      alt={alt}
      className={`model-family-logo${monochrome ? ' is-monochrome' : ''}${className ? ` ${className}` : ''}`}
      data-family={family}
      draggable={false}
      src={source}
    />
  )
}
