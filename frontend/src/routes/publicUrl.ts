export function absolutePublicUrl(
  url: string,
  origin = window.location.origin,
) {
  try {
    return new URL(url, origin).toString()
  } catch {
    return url
  }
}
