export function presentCurrentWorkspace(label: string | null | undefined): string {
  return label?.trim() ?? ''
}
