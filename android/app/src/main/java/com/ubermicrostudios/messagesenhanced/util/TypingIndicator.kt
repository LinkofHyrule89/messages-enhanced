package com.ubermicrostudios.messagesenhanced.util

import com.ubermicrostudios.messagesenhanced.data.model.ConversationDto
import com.ubermicrostudios.messagesenhanced.data.model.ParticipantDto
import kotlin.math.roundToInt

/**
 * In-thread typing indicator: the contact avatar already used for incoming
 * messages, plus three dots that bounce and fade in a loop. No bubble.
 *
 * The wave matches a 1.2s cycle with a peak at 30% and a rest from 60% on,
 * staggered by 200ms. [animationsEnabled] is false when the animator duration
 * scale is 0 (Remove animations / reduced motion); callers then draw still dots.
 */
object TypingIndicator {
    const val CYCLE_MS = 1_200L
    const val STAGGER_MS = 200L
    const val DOT_COUNT = 3
    const val DOT_DIAMETER_DP = 6
    const val DOT_GAP_DP = 5
    const val DOT_LIFT_DP = 4

    /** Same 32dp circle as `sender_avatar` on an incoming row. */
    const val AVATAR_SIZE_DP = 32

    /** `RecyclerView` paddingStart on the thread. */
    const val LIST_PADDING_START_DP = 8

    /** `sender_avatar` marginStart on an incoming row. */
    const val INCOMING_AVATAR_MARGIN_START_DP = 8

    /** Gap between that avatar and the incoming bubble. The dots use the same gap. */
    const val DOT_GAP_FROM_AVATAR_DP = 8

    const val REST_ALPHA = 0.35f
    const val PEAK_ALPHA = 1f
    const val STATIC_ALPHA = 0.7f

    private const val PEAK_AT = 0.30f
    private const val REST_AT = 0.60f

    /** Left edge of an incoming avatar, in dp from the thread's left edge. */
    val avatarInsetDp: Int
        get() = LIST_PADDING_START_DP + INCOMING_AVATAR_MARGIN_START_DP

    fun delayFraction(index: Int): Float = index * STAGGER_MS.toFloat() / CYCLE_MS.toFloat()

    /** Animator duration scale of 0 turns motion off. Any positive scale still animates. */
    fun animationsEnabled(durationScale: Float): Boolean = durationScale > 0f

    data class Dot(val alpha: Float, val lift: Float)

    /** Local time in the 0..1 cycle for [index], after that dot's stagger. */
    fun localTime(progress: Float, index: Int): Float {
        val wrapped = ((progress % 1f) + 1f) % 1f
        val shifted = wrapped - delayFraction(index)
        return if (shifted < 0f) shifted + 1f else shifted
    }

    fun alphaAt(local: Float, animate: Boolean): Float {
        if (!animate) return STATIC_ALPHA
        val t = local.coerceIn(0f, 1f)
        if (t >= REST_AT) return REST_ALPHA
        if (t <= PEAK_AT) return lerp(REST_ALPHA, PEAK_ALPHA, ease(t / PEAK_AT))
        return lerp(PEAK_ALPHA, REST_ALPHA, ease((t - PEAK_AT) / (REST_AT - PEAK_AT)))
    }

    fun liftAt(local: Float, animate: Boolean): Float {
        if (!animate) return 0f
        val t = local.coerceIn(0f, 1f)
        if (t >= REST_AT) return 0f
        if (t <= PEAK_AT) return ease(t / PEAK_AT)
        return 1f - ease((t - PEAK_AT) / (REST_AT - PEAK_AT))
    }

    fun frames(progress: Float, animate: Boolean, count: Int = DOT_COUNT): List<Dot> =
        List(count) { index ->
            val local = localTime(progress, index)
            Dot(alphaAt(local, animate), liftAt(local, animate))
        }

    /** Theme on-surface color with a wave alpha. RGB stays the light or dark ink. */
    fun applyAlpha(color: Int, alpha: Float): Int {
        val a = (alpha.coerceIn(0f, 1f) * 255f).roundToInt().coerceIn(0, 255)
        return (color and 0x00FFFFFF) or (a shl 24)
    }

    sealed interface Announcement {
        data class Named(val name: String) : Announcement
        data class NamedAndMore(val name: String, val more: Int) : Announcement
        data object Someone : Announcement
    }

    /**
     * Who TalkBack should name. A 1:1 with no letter-name falls back to the
     * conversation title. A group never uses the group title as the typer.
     */
    fun announcement(names: List<String>, isGroup: Boolean, title: String): Announcement {
        val named = names.map { it.trim() }.filter { it.isNotEmpty() }
        if (!isGroup) {
            val name = named.firstOrNull { it.any(Char::isLetter) }
                ?: title.trim().takeIf { it.any(Char::isLetter) }
                ?: named.firstOrNull()
            return if (name.isNullOrEmpty()) Announcement.Someone else Announcement.Named(name)
        }
        if (named.isEmpty()) return Announcement.Someone
        if (named.size == 1) return Announcement.Named(named[0])
        return Announcement.NamedAndMore(named[0], named.size - 1)
    }

    data class Subject(
        val displayName: String,
        val initials: String,
        val color: Int,
        val avatarUrl: String?,
    )

    /**
     * Avatar for the typer. Groups use the first named person (photo, or the
     * incoming-message initial and color). A 1:1 uses that contact, the same
     * person the thread header shows, at the incoming-avatar size.
     */
    fun subject(conversation: ConversationDto, origin: String, names: List<String>): Subject {
        val named = names.map { it.trim() }.filter { it.isNotEmpty() }
        val person = resolvePerson(conversation, named)
        val display = displayName(conversation, person, named)
        val number = person?.number?.ifBlank { person.phone }.orEmpty()
        val seed = number.ifBlank { named.firstOrNull() ?: display }
        val url = person?.let { Participants.personAvatarUrl(origin, it) }
        return Subject(
            displayName = display,
            initials = incomingInitials(display),
            color = Participants.phoneColor(person) ?: Participants.avatarColor(seed.ifBlank { "?" }),
            avatarUrl = url,
        )
    }

    private fun resolvePerson(conversation: ConversationDto, named: List<String>): ParticipantDto? {
        val first = named.firstOrNull()
        if (conversation.isGroup) {
            return first?.let { Participants.memberByName(conversation, it) }
        }
        val matched = first?.let { Participants.memberByName(conversation, it) }
        return matched ?: Participants.otherMembers(conversation).firstOrNull()
    }

    private fun displayName(
        conversation: ConversationDto,
        person: ParticipantDto?,
        named: List<String>,
    ): String {
        person?.name?.takeIf { it.isNotBlank() }?.let { return it }
        named.firstOrNull()?.let { return it }
        if (!conversation.isGroup) {
            val title = conversation.unifiedName.ifBlank { conversation.name }
            if (title.isNotBlank()) return title
        }
        return "?"
    }

    /** One letter, matching [com.ubermicrostudios.messagesenhanced.ui.thread.MessageAdapter] sender avatars. */
    fun incomingInitials(display: String): String =
        if (display.any(Char::isLetter)) Formatters.initials(display).take(1) else "#"

    private fun ease(t: Float): Float {
        val x = t.coerceIn(0f, 1f)
        return x * x * (3f - 2f * x)
    }

    private fun lerp(a: Float, b: Float, t: Float): Float = a + (b - a) * t
}
