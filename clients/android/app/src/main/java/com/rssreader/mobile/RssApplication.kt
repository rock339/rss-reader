package com.rssreader.mobile

import android.app.Application
import com.rssreader.mobile.data.ApiClient
import com.rssreader.mobile.data.ArticleImageCache
import com.rssreader.mobile.data.SessionStore
import com.rssreader.mobile.data.SyncRepository
import com.rssreader.mobile.data.db.AppDatabase

class RssApplication : Application() {
    lateinit var sessionStore: SessionStore
        private set
    lateinit var api: ApiClient
        private set
    lateinit var database: AppDatabase
        private set
    lateinit var imageCache: ArticleImageCache
        private set
    lateinit var repository: SyncRepository
        private set

    override fun onCreate() {
        super.onCreate()
        sessionStore = SessionStore(this)
        api = ApiClient(sessionStore.baseUrl, sessionStore.token)
        database = AppDatabase.get(this)
        imageCache = ArticleImageCache(this, api)
        repository = SyncRepository(database, api, imageCache)
    }
}
