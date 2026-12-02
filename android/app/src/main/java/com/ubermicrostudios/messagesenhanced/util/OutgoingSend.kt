package com.ubermicrostudios.messagesenhanced.util

import com.ubermicrostudios.messagesenhanced.data.model.MessageDto

/**
 * Optimistic sends shown in a thread while the network call is still running.
 * Each send keeps its own row. A server copy hides at most one matching row,
 * and a failed row stays until the user leaves the chat.
 */
object OutgoingSend {
    /** Same slack the media echo check already used: a server time slightly before the tap still counts. */
    const val SKEW_MS = 5_000L

    /**
     * Timestamps for bubbles created together, then the next send.
     * Two taps in the same millisecond stay in tap order.
     */
    class Clock {
        private var last: Long = 0

        fun stamps(now: Long, count: Int): List<Long> {
            if (count <= 0) return emptyList()
            var at = maxOf(now, last + 1)
            return List(count) {
                val stamp = at
                at += 1
                last = stamp
                stamp
            }
        }
    }

    /** Local ids from [failedIndex] onward belong to the send that just failed. Earlier ids already left. */
    fun failedIds(localIds: List<String>, failedIndex: Int): Set<String> {
        if (failedIndex < 0 || failedIndex > localIds.lastIndex) return emptySet()
        return localIds.subList(failedIndex, localIds.size).toSet()
    }

    /**
     * Server history, then this chat's optimistic rows that the server does not have yet.
     * Failed rows are kept. One server message accounts for one sending row, closest time first.
     */
    fun merge(server: List<MessageDto>, showing: List<MessageDto>): List<MessageDto> {
        val locals = showing.filter { it.messageId.startsWith("local-") }
        val drop = echoedIds(server, locals.filter { !it.status.contains("FAIL", ignoreCase = true) })
        val pending = locals.filter { it.messageId !in drop }
        return server + pending
    }

    private fun echoedIds(server: List<MessageDto>, sending: List<MessageDto>): Set<String> {
        data class Pairing(val localId: String, val serverIndex: Int, val distance: Long)
        val pairs = ArrayList<Pairing>()
        sending.forEach { local ->
            server.forEachIndexed { index, remote ->
                if (echoes(local, remote)) {
                    pairs.add(Pairing(local.messageId, index, kotlin.math.abs(local.timestampMs - remote.timestampMs)))
                }
            }
        }
        pairs.sortBy { it.distance }
        val usedLocal = HashSet<String>()
        val usedServer = HashSet<Int>()
        for (pair in pairs) {
            if (pair.localId in usedLocal || pair.serverIndex in usedServer) continue
            usedLocal.add(pair.localId)
            usedServer.add(pair.serverIndex)
        }
        return usedLocal
    }

    private fun echoes(local: MessageDto, remote: MessageDto): Boolean {
        if (!remote.isFromMe || remote.messageId.startsWith("local-")) return false
        if (remote.timestampMs < local.timestampMs - SKEW_MS) return false
        if (local.mediaId.isBlank()) return remote.body == local.body
        return remote.mediaId.isNotBlank() &&
            remote.body == local.body &&
            remote.mimeType.substringBefore(';').equals(local.mimeType.substringBefore(';'), ignoreCase = true)
    }
}
