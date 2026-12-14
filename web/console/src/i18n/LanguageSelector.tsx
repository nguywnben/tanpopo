import {useMemo} from 'react';
import {SelectField} from '../ui/primitives/SelectField';
import {SUPPORTED_LOCALES, isSupportedLocale} from './locales';
import {useI18n} from './I18nProvider';

export function LanguageSelector({id = 'language-selector', className = ''}: {id?: string; className?: string}) {
  const {locale, setLocale, t} = useI18n();

  const options = useMemo(
    () => SUPPORTED_LOCALES.map(item => ({value: item.code, label: item.nativeName})),
    [],
  );

  return (
    <div className={className ? `tp-lang-selector ${className}` : 'tp-lang-selector'}>
      <SelectField
        id={id}
        label={t('common.language')}
        isLabelHidden
        size="sm"
        variant="input"
        hasSearch={false}
        options={options}
        value={locale}
        onChange={next => {
          if (isSupportedLocale(next)) {
            setLocale(next);
          }
        }}
      />
    </div>
  );
}
