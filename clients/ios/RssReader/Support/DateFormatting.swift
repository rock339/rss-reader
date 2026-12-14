import Foundation

enum DateFormatting {
    private static let formatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_CN")
        formatter.dateFormat = "MM-dd HH:mm"
        return formatter
    }()

    static func short(_ date: Date?) -> String {
        guard let date else { return "" }
        return formatter.string(from: date)
    }
}
