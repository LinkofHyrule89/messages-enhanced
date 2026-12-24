package com.ubermicrostudios.messagesenhanced.push

import android.annotation.SuppressLint
import android.content.Context
import com.ubermicrostudios.messagesenhanced.data.model.JsonConfig
import dagger.hilt.android.qualifiers.ApplicationContext
import kotlinx.serialization.encodeToString
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Per-conversation unread lines. The list is kept in memory and written through
 * to preferences so a process restart can rebuild the same MessagingStyle history.
 */
@Singleton
class ConversationNotificationStore @Inject constructor(
    @ApplicationContext context: Context,
) {
    private val prefs = context.applicationContext.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
    private val lock = Any()

    init {
        MessageNotificationIds.bindPersistence(context)
    }

    @Volatile
    private var memory: List<NotifThread>? = null

    @Volatile
    private var seenMemory: LinkedHashSet<String>? = null

    fun snapshot(): List<NotifThread> = synchronized(lock) { load() }

    /** True when this message id was already posted (survives dismiss). */
    fun wasShown(messageId: String): Boolean = synchronized(lock) {
        val id = messageId.trim()
        id.isNotEmpty() && loadSeen().contains(id)
    }

    fun markShown(messageId: String) = synchronized(lock) {
        val id = messageId.trim()
        if (id.isEmpty()) return
        val seen = loadSeen()
        if (!seen.add(id)) return
        while (seen.size > SEEN_MAX) {
            val first = seen.first()
            seen.remove(first)
        }
        seenMemory = seen
        prefs.edit().putString(SEEN_KEY, seen.joinToString("\n")).apply()
    }

    fun update(block: (List<NotifThread>) -> List<NotifThread>): List<NotifThread> = synchronized(lock) {
        val next = block(load())
        memory = next
        prefs.edit().putString(KEY, JsonConfig.json.encodeToString(next)).apply()
        next
    }

    /**
     * Returns the history that was stored, then commits an empty list.
     * commit, not apply, so sign-out finishes the wipe before the process moves on.
     */
    @SuppressLint("ApplySharedPref")
    fun clear(): List<NotifThread> = synchronized(lock) {
        val previous = load()
        memory = emptyList()
        seenMemory = LinkedHashSet()
        prefs.edit().remove(KEY).remove(SEEN_KEY).commit()
        previous
    }

    private fun loadSeen(): LinkedHashSet<String> {
        seenMemory?.let { return it }
        val parsed = LinkedHashSet<String>()
        prefs.getString(SEEN_KEY, null).orEmpty().lineSequence()
            .map { it.trim() }
            .filter { it.isNotEmpty() }
            .forEach { parsed.add(it) }
        seenMemory = parsed
        return parsed
    }

    private fun load(): List<NotifThread> {
        memory?.let { return it }
        val raw = prefs.getString(KEY, null).orEmpty()
        val parsed = if (raw.isBlank()) {
            emptyList()
        } else {
            runCatching { JsonConfig.json.decodeFromString<List<NotifThread>>(raw) }.getOrDefault(emptyList())
        }
        memory = parsed
        return parsed
    }

    private companion object {
        const val PREFS = "me_native_message_notifications"
        const val KEY = "history"
        const val SEEN_KEY = "seen"
        const val SEEN_MAX = 400
    }
}
