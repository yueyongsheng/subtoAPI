import { describe, expect, it } from 'vitest'
import { getLocale, i18n, initI18n, loadLocaleMessages } from '../index'

describe('login startup translations', () => {
  it('keeps login, agreements and TOTP ready, then expands to the full locale', async () => {
    await initI18n(true)
    const locale = getLocale()
    const initial = i18n.global.getLocaleMessage(locale)
    expect(initial).toHaveProperty('auth.welcomeBack')
    expect(initial).toHaveProperty('home.login')
    expect(initial).toHaveProperty('profile.totp.loginTitle')
    expect(initial).toHaveProperty('legal.loginAgreementPrompt')
    expect(initial).not.toHaveProperty('admin')
    await loadLocaleMessages(locale)
    expect(i18n.global.getLocaleMessage(locale)).toHaveProperty('admin')
    await initI18n(true)
    expect(i18n.global.getLocaleMessage(locale)).toHaveProperty('admin')
  })
})
