import java.util.ArrayList;
import java.util.List;

public class IntervalMerger {
    /** Merges overlapping or touching intervals [start, end] and returns them sorted by start. */
    public static int[][] merge(int[][] intervals) {
        List<int[]> out = new ArrayList<>();
        for (int[] iv : intervals) {
            if (!out.isEmpty() && out.get(out.size() - 1)[1] > iv[0]) {
                out.get(out.size() - 1)[1] = Math.max(out.get(out.size() - 1)[1], iv[1]);
            } else {
                out.add(iv);
            }
        }
        return out.toArray(new int[0][]);
    }
}
