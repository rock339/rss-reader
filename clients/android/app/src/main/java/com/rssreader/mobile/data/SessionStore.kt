package com.rssreader.mobile.data

import android.content.Context
import android.content.SharedPreferences
import androidx.security.crypto.EncryptedSharedPreferences
import androidx.security.crypto.MasterKeys

/**
 * Device token storage. Tokens live in EncryptedSharedPreferences
 * (AES-256-GCM values, AES-256-SIV keys) so a device backup or rooted
 * filesystem dump cannot read them in plaintext.
 */
class SessionStore(context: Context) {
    private val masterKeyAlias: String = MasterKeys.getOrCreate(MasterKeys.AES256_GCM_SPEC)

    private val prefs: SharedPreferences = EncryptedSharedPreferences.create(
        FILE_NAME,
        masterKeyAlias,
        context.applicationContext,
        EncryptedSharedPreferences.PrefKeyEncryptionScheme.AES256_SIV,
        EncryptedSharedPreferences.PrefValueEncryptionScheme.AES256_GCM
    )

    var baseUrl: String
        get() = prefs.getString(KEY_BASE_URL, DEFAULT_BASE_URL) ?: DEFAULT_BASE_URL
        set(value) = prefs.edit().putString(KEY_BASE_URL, value).apply()

    var token: String?
        get() = prefs.getString(KEY_TOKEN, null)
        set(value) = prefs.edit().putString(KEY_TOKEN, value).apply()

    var tokenId: String?
        get() = prefs.getString(KEY_TOKEN_ID, null)
        set(value) = prefs.edit().putString(KEY_TOKEN_ID, value).apply()

    var email: String
        get() = prefs.getString(KEY_EMAIL, "") ?: ""
        set(value) = prefs.edit().putString(KEY_EMAIL, value).apply()

    var deviceName: String
        get() = prefs.getString(KEY_DEVICE_NAME, "android") ?: "android"
        set(value) = prefs.edit().putString(KEY_DEVICE_NAME, value).apply()

    val isLoggedIn: Boolean
        get() = !token.isNullOrBlank()

    fun save(baseUrl: String, email: String, token: String, tokenId: String, deviceName: String) {
        prefs.edit()
            .putString(KEY_BASE_URL, baseUrl.trim())
            .putString(KEY_EMAIL, email)
            .putString(KEY_TOKEN, token)
            .putString(KEY_TOKEN_ID, tokenId)
            .putString(KEY_DEVICE_NAME, deviceName)
            .apply()
    }

    fun clearToken() {
        prefs.edit().remove(KEY_TOKEN).remove(KEY_TOKEN_ID).apply()
    }

    companion object {
        const val DEFAULT_BASE_URL = "http://10.0.2.2:8080"
        private const val FILE_NAME = "rss_session"
        private const val KEY_BASE_URL = "base_url"
        private const val KEY_TOKEN = "token"
        private const val KEY_TOKEN_ID = "token_id"
        private const val KEY_EMAIL = "email"
        private const val KEY_DEVICE_NAME = "device_name"
    }
}
