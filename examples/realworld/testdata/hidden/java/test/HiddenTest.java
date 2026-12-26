import java.util.Arrays;

public class HiddenTest {
    static void check(String name, int[][] in, int[][] want) {
        int[][] got = IntervalMerger.merge(in);
        if (!Arrays.deepEquals(got, want)) {
            throw new AssertionError(name + ": got " + Arrays.deepToString(got) + ", want " + Arrays.deepToString(want));
        }
        System.out.println("PASS " + name);
    }

    public static void main(String[] args) {
        check("empty", new int[][]{}, new int[][]{});
        check("nested", new int[][]{{1, 10}, {2, 3}, {4, 5}}, new int[][]{{1, 10}});
        check("negatives", new int[][]{{-5, -1}, {-2, 2}}, new int[][]{{-5, 2}});
        int[][] in = {{5, 6}, {1, 2}, {2, 3}};
        int[][] copy = {{5, 6}, {1, 2}, {2, 3}};
        IntervalMerger.merge(in);
        if (!Arrays.deepEquals(in, copy)) throw new AssertionError("input was modified: " + Arrays.deepToString(in));
        System.out.println("PASS input untouched");
    }
}
