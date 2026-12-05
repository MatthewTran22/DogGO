// Rounded down, so a little downtime never displays as 100%.
export function formatUptime(percent: number): string {
  if (percent >= 100) return '100%'
  return `${(Math.floor(percent * 100) / 100).toFixed(2)}%`
}
