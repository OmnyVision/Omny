import i18n from 'i18next'
import { initReactI18next } from 'react-i18next'
import { ru } from './locales/ru'
import { en } from './locales/en'

const STORAGE_KEY = 'omny-lang'

// Приоритет: сохранённый выбор > дефолт 'ru' (browser locale не используется).
const saved = typeof localStorage !== 'undefined' ? localStorage.getItem(STORAGE_KEY) : null

i18n.use(initReactI18next).init({
  resources: {
    ru: { translation: ru.translation },
    en: { translation: en.translation },
  },
  lng: saved || 'ru', // ← язык по умолчанию
  fallbackLng: 'ru', // ← fallback тоже RU
  interpolation: { escapeValue: false },
})

// Сохраняем выбор языка при переключении.
i18n.on('languageChanged', (lng) => {
  localStorage.setItem(STORAGE_KEY, lng)
})

export default i18n
