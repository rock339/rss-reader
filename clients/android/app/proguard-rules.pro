# Keep serialization generated serializers for DTOs used over the wire.
-keepattributes *Annotation*, InnerClasses
-dontnote kotlinx.serialization.**
-keepclassmembers class com.rssreader.mobile.data.** { *** Companion; }
-keepclasseswithmembers class com.rssreader.mobile.data.** { kotlinx.serialization.KSerializer serializer(...); }
