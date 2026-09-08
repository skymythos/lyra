import { getFamilyLogoSource, isMonochromeFamilyLogo } from './familyLogoMetadata'

interface ModelFamilyLogoProps {
  family: string
  className?: string
  alt?: string
}

export function ModelFamilyLogo({ family, className = '', alt = '' }: ModelFamilyLogoProps) {
  const source = getFamilyLogoSource(family)

  if (!source) return null

  const monochrome = isMonochromeFamilyLogo(family)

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
