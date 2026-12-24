package io.github.lewin671.remoteagent

import java.io.ByteArrayOutputStream
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import io.github.lewin671.remoteagent.ui.Nav
import io.github.lewin671.remoteagent.ui.forPage

class RoutesTest {
    /** What Navigation does to a path argument: URI percent-decoding, where "+" stays "+". */
    private fun navDecode(s: String): String {
        val out = ByteArrayOutputStream()
        var i = 0
        while (i < s.length) {
            if (s[i] == '%') {
                out.write(s.substring(i + 1, i + 3).toInt(16))
                i += 3
            } else {
                out.write(s[i].code)
                i++
            }
        }
        return out.toString(Charsets.UTF_8)
    }

    @Test
    fun projectPathsSurviveTheRoute() {
        for (path in listOf("/work/C++", "/a/100% done", "/a/50%2B", "/home/me/项目 一", "/x/a?b&c=d#e", "/t/~.-_", "C:\\\\work\\\\a+b")) {
            val arg = routeArg(path)
            // One path segment, with nothing Navigation would read as a query.
            assertTrue(arg, arg.none { it in "/?&#+ " })
            assertEquals(path, navDecode(arg))
        }
    }

    @Test
    fun routeHelpersEscapeParametersAndRejectInvalidExtras() {
        for (bad in listOf("", "   ", ".", "..", "a\nb", "a\u0000b")) {
            assertNull(bad, sanitizeRouteExtra(bad))
            assertNull(bad, sessionRoute(bad))
            assertNull(bad, machineStatusRoute(bad))
            assertNull(bad, approvalRoute(bad, "ap1"))
            assertNull(bad, approvalRoute("s1", bad))
        }

        val sRoute = sessionRoute("s1/../../pair?replace=evil#x")!!
        assertEquals("session/s1%2F..%2F..%2Fpair%3Freplace%3Devil%23x", sRoute)
        assertEquals("s1/../../pair?replace=evil#x", navDecode(sRoute.removePrefix("session/")))

        val mRoute = machineStatusRoute("m/1?a=b")!!
        assertEquals("machine/m%2F1%3Fa%3Db", mRoute)
        assertEquals("m/1?a=b", navDecode(mRoute.removePrefix("machine/")))

        val aRoute = approvalRoute("s/1", "a?2&3")!!
        assertEquals("approval/s%2F1/a%3F2%263", aRoute)
        val parts = aRoute.split('/')
        assertEquals(3, parts.size)
        assertEquals("s/1", navDecode(parts[1]))
        assertEquals("a?2&3", navDecode(parts[2]))
    }

    /** The second tap of a double tap lands on a page that is already leaving: it must not take the one under it. */
    @Test
    fun aPagesBackClosesOnlyThatPage() {
        val stack = mutableListOf("home", "settings", "devices")
        val pop = { stack.removeAt(stack.lastIndex); Unit }
        val nav = Nav(pop, {}, {}, {}, {}, {}, {}, {}, { _, _ -> }, {}, {}, {}, leaveRun = { _, _ -> pop() })
        val page = nav.forPage { stack.last() == "devices" }
        page.back()
        page.back()
        page.leaveRun("m", "t")
        assertEquals(listOf("home", "settings"), stack)
    }
}
