#include <iostream>
#include <vector>

int main() {
    std::vector<int> values{1, 2, 3};
    int& first = values[0];
    values.push_back(4);
    first = 10;
    std::cout << values[0] << "\n";
    return 0;
}
