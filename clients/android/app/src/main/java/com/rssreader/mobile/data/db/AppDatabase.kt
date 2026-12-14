package com.rssreader.mobile.data.db

import android.content.Context
import androidx.room.Database
import androidx.room.Room
import androidx.room.RoomDatabase

@Database(
    entities = [
        ArticleEntity::class,
        BodyEntity::class,
        SubscriptionEntity::class,
        FolderEntity::class,
        PendingOpEntity::class,
        MetaEntity::class,
        StagingArticleEntity::class
    ],
    version = 1,
    exportSchema = false
)
abstract class AppDatabase : RoomDatabase() {
    abstract fun dao(): RssDao

    companion object {
        @Volatile
        private var instance: AppDatabase? = null

        fun get(context: Context): AppDatabase = instance ?: synchronized(this) {
            instance ?: Room.databaseBuilder(
                context.applicationContext,
                AppDatabase::class.java,
                "rss-reader.db"
            ).fallbackToDestructiveMigration().build().also { instance = it }
        }
    }
}
