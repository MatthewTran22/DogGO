import styles from './Logo.module.css'

type Props = {
  size?: 'sm' | 'lg'
}

function Logo({ size = 'sm' }: Props) {
  return (
    <div
      className={`${styles.logo} ${styles[size]}`}
      aria-label="DogGO"
      role="img"
    >
      <span className={styles.accessibleName}>DogGO</span>
      <span className={styles.wordmark} aria-hidden="true">
        DogG
        <img
          className={styles.gopherO}
          src="/doggo-mascot-128.webp"
          alt=""
        />
      </span>
    </div>
  )
}

export default Logo
