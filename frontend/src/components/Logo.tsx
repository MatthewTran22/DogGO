import styles from './Logo.module.css'

type Props = {
  size?: 'sm' | 'lg'
}

function Logo({ size = 'sm' }: Props) {
  return <div className={`${styles.logo} ${styles[size]}`}>DogGO</div>
}

export default Logo
