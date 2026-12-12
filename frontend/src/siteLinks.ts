// Public links and contact points used across the site and the policy pages.
export const GITHUB_URL = 'https://github.com/vietnguyen2358/DogGO'
export const ISSUES_URL = `${GITHUB_URL}/issues`
// Private channel for privacy and legal requests (deletion, access, etc.).
// GitHub issues are public, so they are not used for personal data.
export const PRIVACY_EMAIL = 'localdevmatt126@gmail.com'

export const LEGAL_PAGES = [
  { path: '/terms', title: 'Terms of Service' },
  { path: '/privacy', title: 'Privacy Policy' },
  { path: '/refunds', title: 'Refund Policy' },
  { path: '/accessibility', title: 'Accessibility' },
] as const
