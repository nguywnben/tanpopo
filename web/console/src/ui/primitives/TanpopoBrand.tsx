import {useI18n} from '../../i18n/I18nProvider';
import {Link} from '../../router/RouterContext';
import {TanpopoMark} from './index';

export function TanpopoBrand({
  href,
  className = '',
}: {
  href?: string;
  className?: string;
}) {
  const {t} = useI18n();
  const classes = className ? `tp-brand ${className}` : 'tp-brand';
  const content = (
    <>
      <TanpopoMark size={20} />
      <span className="tp-brand-text">{t('common.brandName')}</span>
    </>
  );

  if (href) {
    return (
      <Link href={href} className={classes}>
        {content}
      </Link>
    );
  }

  return <div className={classes}>{content}</div>;
}
