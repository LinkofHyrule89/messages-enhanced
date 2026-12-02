package com.ubermicrostudios.messagesenhanced

import com.ubermicrostudios.messagesenhanced.data.model.MessageDto
import com.ubermicrostudios.messagesenhanced.util.OutgoingSend
import org.junit.Assert.assertEquals
import org.junit.Test

class OutgoingSendTest {
    @Test fun stampsStayInTapOrderAcrossTheSameMillisecond() {
        val clock = OutgoingSend.Clock()
        assertEquals(listOf(1_000L, 1_001L), clock.stamps(1_000L, 2))
        assertEquals(listOf(1_002L, 1_003L), clock.stamps(1_000L, 2))
        assertEquals(listOf(2_000L), clock.stamps(2_000L, 1))
    }

    @Test fun failureMarksOnlyThatSendFromTheFailedPartOn() {
        assertEquals(setOf("b", "c"), OutgoingSend.failedIds(listOf("a", "b", "c"), 1))
        assertEquals(setOf("a", "b"), OutgoingSend.failedIds(listOf("a", "b"), 0))
        assertEquals(emptySet<String>(), OutgoingSend.failedIds(listOf("a"), -1))
        assertEquals(emptySet<String>(), OutgoingSend.failedIds(listOf("a"), 2))
    }

    @Test fun inFlightSendsKeepTheirOrderAndTheirOwnState() {
        val server = listOf(row("server", "older", at = 1))
        val showing = listOf(
            row("server", "older", at = 1),
            row("local-1", "one", status = "OUTGOING_SENDING", fromMe = true, at = 10),
            row("local-2", "two", status = "OUTGOING_SENDING", fromMe = true, at = 11),
            row("local-3", "two", status = "OUTGOING_FAILED", fromMe = true, at = 12),
        )
        assertEquals(
            listOf("server", "local-1", "local-2", "local-3"),
            OutgoingSend.merge(server, showing).map { it.messageId },
        )
    }

    @Test fun oneServerCopyHidesOnlyTheMatchingSend() {
        val server = listOf(row("echo", "hi", fromMe = true, at = 5_000))
        val showing = listOf(
            row("local-a", "hi", status = "OUTGOING_SENDING", fromMe = true, at = 5_000),
            row("local-b", "hi", status = "OUTGOING_SENDING", fromMe = true, at = 5_100),
        )
        assertEquals(
            listOf("echo", "local-b"),
            OutgoingSend.merge(server, showing).map { it.messageId },
        )
    }

    @Test fun anOlderCopyDoesNotHideANewSend() {
        val server = listOf(row("old", "hi", fromMe = true, at = 1_000))
        val showing = server + listOf(
            row("local-new", "hi", status = "OUTGOING_SENDING", fromMe = true, at = 50_000),
        )
        assertEquals(
            listOf("old", "local-new"),
            OutgoingSend.merge(server, showing).map { it.messageId },
        )
    }

    @Test fun aFailedSendStaysAfterRefresh() {
        val server = listOf(row("old", "hi", fromMe = true, at = 20_000))
        val showing = server + listOf(
            row("local-failed", "hi", status = "OUTGOING_FAILED", fromMe = true, at = 20_000),
        )
        val merged = OutgoingSend.merge(server, showing)
        assertEquals(listOf("old", "local-failed"), merged.map { it.messageId })
        assertEquals("OUTGOING_FAILED", merged.last().status)
    }

    private fun row(
        id: String,
        body: String,
        status: String = "",
        fromMe: Boolean = false,
        at: Long = 1,
    ) = MessageDto(
        messageId = id,
        body = body,
        status = status,
        isFromMe = fromMe,
        timestampMs = at,
    )
}
