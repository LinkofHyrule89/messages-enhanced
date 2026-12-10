package com.ubermicrostudios.messagesenhanced

import com.ubermicrostudios.messagesenhanced.data.model.ConversationDto
import com.ubermicrostudios.messagesenhanced.data.model.ParticipantDto
import com.ubermicrostudios.messagesenhanced.util.Participants
import com.ubermicrostudios.messagesenhanced.util.TypingIndicator
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TypingIndicatorTest {

    @Test
    fun incomingAvatarInsetMatchesTheMessageRow() {
        assertEquals(32, TypingIndicator.AVATAR_SIZE_DP)
        assertEquals(
            TypingIndicator.LIST_PADDING_START_DP + TypingIndicator.INCOMING_AVATAR_MARGIN_START_DP,
            TypingIndicator.avatarInsetDp,
        )
        assertEquals(16, TypingIndicator.avatarInsetDp)
        assertEquals(8, TypingIndicator.DOT_GAP_FROM_AVATAR_DP)
        assertTrue(TypingIndicator.DOT_DIAMETER_DP * TypingIndicator.DOT_COUNT < TypingIndicator.AVATAR_SIZE_DP)
    }

    @Test
    fun durationScaleZeroHoldsTheDotsStill() {
        assertTrue(TypingIndicator.animationsEnabled(1f))
        assertTrue(TypingIndicator.animationsEnabled(0.5f))
        assertEquals(false, TypingIndicator.animationsEnabled(0f))
        assertEquals(false, TypingIndicator.animationsEnabled(-1f))
        val still = TypingIndicator.frames(0.3f, animate = false)
        assertEquals(TypingIndicator.DOT_COUNT, still.size)
        assertTrue(still.all { it.lift == 0f && it.alpha == TypingIndicator.STATIC_ALPHA })
    }

    @Test
    fun dotsWaveThenRestAndTheLoopMeetsItself() {
        assertEquals(0f, TypingIndicator.liftAt(0f, animate = true), 0f)
        assertEquals(TypingIndicator.REST_ALPHA, TypingIndicator.alphaAt(0f, animate = true), 0f)
        assertEquals(1f, TypingIndicator.liftAt(0.30f, animate = true), 0f)
        assertEquals(TypingIndicator.PEAK_ALPHA, TypingIndicator.alphaAt(0.30f, animate = true), 0f)
        assertEquals(0f, TypingIndicator.liftAt(0.60f, animate = true), 0f)
        assertEquals(0f, TypingIndicator.liftAt(1f, animate = true), 0f)

        val mid = TypingIndicator.liftAt(0.15f, animate = true)
        assertTrue(mid > 0f && mid < 1f)

        val wave = TypingIndicator.frames(0.30f, animate = true)
        assertTrue(wave[0].lift > wave[1].lift)
        assertTrue(wave[1].lift > wave[2].lift)

        val staggered = TypingIndicator.localTime(0.30f + TypingIndicator.delayFraction(1), 1)
        assertEquals(0.30f, staggered, 0.0001f)
        assertEquals(TypingIndicator.frames(0f, true), TypingIndicator.frames(1f, true))
        assertEquals(TypingIndicator.frames(0f, true), TypingIndicator.frames(2f, true))
    }

    @Test
    fun dotColorKeepsThemeInkInLightAndDark() {
        val onDark = TypingIndicator.applyAlpha(0xFFF2F4F7.toInt(), TypingIndicator.REST_ALPHA)
        assertEquals(0xF2F4F7, onDark and 0xFFFFFF)
        assertTrue(onDark ushr 24 in 80..100)

        val onLight = TypingIndicator.applyAlpha(0xFF1C1B1F.toInt(), TypingIndicator.PEAK_ALPHA)
        assertEquals(0xFF1C1B1F.toInt(), onLight)

        val held = TypingIndicator.applyAlpha(0xFF1C1B1F.toInt(), TypingIndicator.STATIC_ALPHA)
        assertEquals(0x1C1B1F, held and 0xFFFFFF)
        assertTrue(held ushr 24 in 160..200)
    }

    @Test
    fun announcementNamesTheTyper() {
        assertEquals(
            TypingIndicator.Announcement.Named("Ada"),
            TypingIndicator.announcement(listOf("Ada"), isGroup = true, title = "Team"),
        )
        assertEquals(
            TypingIndicator.Announcement.NamedAndMore("Ada", 1),
            TypingIndicator.announcement(listOf(" Ada ", "Bea"), isGroup = true, title = "Team"),
        )
        assertEquals(
            TypingIndicator.Announcement.Someone,
            TypingIndicator.announcement(listOf("", " "), isGroup = true, title = "Team"),
        )
        assertEquals(
            TypingIndicator.Announcement.Named("Mom"),
            TypingIndicator.announcement(listOf(""), isGroup = false, title = "Mom"),
        )
        assertEquals(
            TypingIndicator.Announcement.Named("Mom"),
            TypingIndicator.announcement(listOf("15555550100"), isGroup = false, title = "Mom"),
        )
        assertEquals(
            TypingIndicator.Announcement.Named("Ada"),
            TypingIndicator.announcement(listOf("Ada"), isGroup = false, title = "Mom"),
        )
        assertEquals(
            TypingIndicator.Announcement.Someone,
            TypingIndicator.announcement(listOf(""), isGroup = false, title = " "),
        )
    }

    @Test
    fun directThreadUsesTheOtherPersonsAvatar() {
        val direct = ConversationDto(
            conversationId = "c1",
            name = "Ada Lovelace",
            unifiedName = "Ada Lovelace",
            participants = """
                [{"name":"Me","is_me":true,"id":"me","number":"15555550000"},
                 {"name":"Ada Lovelace","id":"ada","number":"15555550100"}]
            """.trimIndent(),
        )
        val subject = TypingIndicator.subject(direct, "https://h", listOf(""))
        assertEquals("Ada Lovelace", subject.displayName)
        assertEquals("A", subject.initials)
        assertEquals(Participants.avatarColor("15555550100"), subject.color)
        assertEquals(
            "https://h/api/avatar?v=2&source=sms&participant_id=ada&phone=15555550100",
            subject.avatarUrl,
        )
    }

    @Test
    fun directThreadWithoutParticipantsFallsBackToTheTitle() {
        val direct = ConversationDto(conversationId = "c", name = "Mom", unifiedName = "Mom")
        val subject = TypingIndicator.subject(direct, "https://h", listOf(""))
        assertEquals("Mom", subject.displayName)
        assertEquals("M", subject.initials)
        assertNull(subject.avatarUrl)
        assertEquals(Participants.avatarColor("Mom"), subject.color)
    }

    @Test
    fun groupUsesTheFirstTyperAndTheIncomingAvatarFallback() {
        val group = ConversationDto(
            conversationId = "g",
            name = "Team",
            isGroup = true,
            participants = """
                [{"name":"Ada Lovelace","id":"ada","number":"15555550100","color":"#81C995"},
                 {"name":"Bea","id":"bea","number":"15555550101"}]
            """.trimIndent(),
        )
        val first = TypingIndicator.subject(group, "https://h", listOf("Bea", "Ada Lovelace"))
        assertEquals("Bea", first.displayName)
        assertEquals("B", first.initials)
        assertEquals(Participants.avatarColor("15555550101"), first.color)
        assertEquals(
            "https://h/api/avatar?v=2&source=sms&participant_id=bea&phone=15555550101",
            first.avatarUrl,
        )

        val colored = TypingIndicator.subject(group, "https://h", listOf("Ada Lovelace"))
        assertEquals("A", colored.initials)
        assertEquals(Participants.phoneColor(ParticipantDto(color = "#81C995")), colored.color)
        assertTrue(colored.avatarUrl!!.contains("participant_id=ada"))

        val unknown = TypingIndicator.subject(group, "https://h", listOf("Casey", "Bea"))
        assertEquals("Casey", unknown.displayName)
        assertEquals("C", unknown.initials)
        assertNull(unknown.avatarUrl)
        assertEquals(Participants.avatarColor("Casey"), unknown.color)

        val number = TypingIndicator.subject(group, "https://h", listOf("15555550999"))
        assertEquals("#", number.initials)
    }
}
