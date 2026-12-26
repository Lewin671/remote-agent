import SwiftUI

let machineStatusSwapMs = 350.0

func swapOldAlpha(_ tMs: Double) -> Double {
    tMs <= 100 ? max(0, 1 - tMs / 100) : 0
}

func swapNewAlpha(_ tMs: Double) -> Double {
    tMs >= 230 ? min(1, max(0, (tMs - 230) / 120)) : 0
}

// MARK: The swap of the main chart and a small card

enum SwapRole: Hashable {
    case bg(StatusMetric), hero(StatusMetric), small(StatusMetric), disk
}

struct SwapRoleKey: LayoutValueKey {
    static let defaultValue = SwapRole.disk
}

private func lerp(_ a: CGRect, _ b: CGRect, _ t: Double) -> CGRect {
    let f = CGFloat(t)
    return CGRect(
        x: a.minX + (b.minX - a.minX) * f,
        y: a.minY + (b.minY - a.minY) * f,
        width: a.width + (b.width - a.width) * f,
        height: a.height + (b.height - a.height) * f
    )
}

/// The main chart and the two small cards: interpolates all three frames during the CPU/memory swap.
struct SwapLayout: Layout {
    var t: Double
    var stacked = false
    var animatableData: Double {
        get { t }
        set { t = newValue }
    }
    private let gap: CGFloat = 12

    private struct Solved {
        var cpu: CGRect, memory: CGRect, disk: CGRect, height: CGFloat
    }

    private func frames(hero: CGFloat, small: CGFloat, disk: CGFloat, width: CGFloat) -> (hero: CGRect, small: CGRect, disk: CGRect, height: CGFloat) {
        let heroR = CGRect(x: 0, y: 0, width: width, height: hero)
        if stacked {
            let smallR = CGRect(x: 0, y: hero + gap, width: width, height: max(168, small))
            let diskR = CGRect(x: 0, y: smallR.maxY + gap, width: width, height: max(168, disk))
            return (heroR, smallR, diskR, diskR.maxY)
        }
        let half = (width - gap) / 2
        let row = max(168, small, disk)
        return (heroR, CGRect(x: 0, y: hero + gap, width: half, height: row), CGRect(x: half + gap, y: hero + gap, width: half, height: row), hero + gap + row)
    }

    private func solve(_ subviews: Subviews, width: CGFloat) -> Solved {
        var map = [SwapRole: LayoutSubview]()
        for s in subviews { map[s[SwapRoleKey.self]] = s }
        let small = stacked ? width : (width - gap) / 2
        func height(_ role: SwapRole, _ w: CGFloat) -> CGFloat {
            map[role]?.sizeThatFits(ProposedViewSize(width: w, height: nil)).height ?? 0
        }
        let heroCPU = height(.hero(.cpu), width), heroMem = height(.hero(.memory), width)
        let smallCPU = height(.small(.cpu), small), smallMem = height(.small(.memory), small), disk = height(.disk, small)
        let a = frames(hero: heroCPU, small: smallMem, disk: disk, width: width)
        let b = frames(hero: heroMem, small: smallCPU, disk: disk, width: width)
        return Solved(
            cpu: lerp(a.hero, b.small, t),
            memory: lerp(a.small, b.hero, t),
            disk: lerp(a.disk, b.disk, t),
            height: a.height + (b.height - a.height) * CGFloat(t)
        )
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let w = proposal.width ?? 358
        return CGSize(width: w, height: solve(subviews, width: w).height)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let solved = solve(subviews, width: bounds.width)
        for s in subviews {
            let frame: CGRect
            switch s[SwapRoleKey.self] {
            case .bg(let m), .hero(let m), .small(let m): frame = m == .cpu ? solved.cpu : solved.memory
            case .disk: frame = solved.disk
            }
            s.place(at: CGPoint(x: bounds.minX + frame.minX, y: bounds.minY + frame.minY), anchor: .topLeading, proposal: ProposedViewSize(frame.size))
        }
    }
}

struct SwapFade: ViewModifier, @preconcurrency Animatable {
    var t: Double
    let isNew: Bool
    var animatableData: Double {
        get { t }
        set { t = newValue }
    }

    func body(content: Content) -> some View {
        content.opacity(isNew ? swapNewAlpha(t * machineStatusSwapMs) : swapOldAlpha(t * machineStatusSwapMs))
    }
}
