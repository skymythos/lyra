import type { Member } from '@/api/types'

const AVATAR_COLORS = [
  '#e8590c',
  '#2f9e44',
  '#1971c2',
  '#7048e8',
  '#c2255c',
  '#0b7285',
  '#a61e4d',
  '#e67700'
]

function avatarColor(seed: string) {
  let hash = 0
  for (const char of seed) hash = (hash * 31 + char.charCodeAt(0)) | 0
  return AVATAR_COLORS[Math.abs(hash) % AVATAR_COLORS.length]
}

type AvatarMember = Pick<Member, 'user_id' | 'name' | 'email' | 'avatar_url'>

/** Avatar image when one is set, otherwise an initial letter on a stable color. */
export function MemberAvatar({ member, size = 28 }: { member: AvatarMember; size?: number }) {
  if (member.avatar_url) {
    return (
      <img
        src={member.avatar_url}
        alt=""
        className="shrink-0 rounded-full object-cover"
        style={{ width: size, height: size }}
      />
    )
  }
  return (
    <span
      aria-hidden
      className="flex shrink-0 items-center justify-center rounded-full text-white"
      style={{
        width: size,
        height: size,
        backgroundColor: avatarColor(member.user_id || member.name || '?'),
        fontSize: size * 0.5
      }}>
      {(member.name || member.email || '?').trim().charAt(0).toUpperCase()}
    </span>
  )
}
