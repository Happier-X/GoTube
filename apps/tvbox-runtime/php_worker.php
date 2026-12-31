<?php
// One request, one locally approved Spider. The service supplies the CLI path.
declare(strict_types=1);

ini_set('display_errors', '0');
ini_set('log_errors', '0');
ob_start(static function () { return ''; }, 4096);

function tvboxDispatch(string $file, array $request) {
    $value = $request['value'] ?? '';
    $page = (string) max(1, (int) ($request['page'] ?? 1));
    $methods = [
        'home' => ['homeContent', [true]],
        'homeVod' => ['homeVideoContent', []],
        'category' => ['categoryContent', [$value, $page, true, $request['filters'] ?? []]],
        'search' => ['searchContent', [$value, false, $page]],
        'detail' => ['detailContent', [[$value]]],
        'play' => ['playerContent', [$request['flag'] ?? '', $value, []]],
        'action' => ['action', [$value]],
    ];
    if (!isset($methods[$request['op']])) {
        throw new InvalidArgumentException();
    }
    [$method, $args] = $methods[$request['op']];
    if (ini_get('allow_url_include') ||
        !preg_match('~^(?:/(?!/)|[A-Za-z]:[/\\\\])~', $file) ||
        strtolower(pathinfo($file, PATHINFO_EXTENSION)) !== 'php' || !is_file($file)) {
        throw new InvalidArgumentException();
    }
    set_include_path(dirname($file) . PATH_SEPARATOR . get_include_path());
    $plugin = (static function ($path) { return require $path; })($file);
    $spider = is_object($plugin) ? $plugin : new Spider();
    if (method_exists($spider, 'init')) {
        tvboxInvoke($spider, 'init', [$request['ext'] ?? '', $request['siteKey'] ?? '']);
    }
    return tvboxInvoke($spider, $method, $args);
}

function tvboxInvoke($spider, string $method, array $args) {
    $fn = new ReflectionMethod($spider, $method);
    if (!$fn->isPublic()) {
        throw new InvalidArgumentException();
    }
    if (!$fn->isVariadic()) {
        $args = array_slice($args, 0, $fn->getNumberOfParameters());
    }
    return $fn->invokeArgs($spider, $args);
}

try {
    if (PHP_SAPI !== 'cli' || $argc !== 2) {
        exit(1);
    }
    $raw = stream_get_contents(STDIN, (1 << 20) + 1);
    if (strlen($raw) > (1 << 20)) {
        exit(1);
    }
    $request = json_decode($raw, true, 64, JSON_THROW_ON_ERROR);
    $result = tvboxDispatch($argv[1], $request);
    if (is_string($result)) {
        if ($request['op'] === 'play' && strpos($result, 'https://') === 0) {
            $result = ['url' => $result];
        } elseif ($request['op'] !== 'action' || preg_match('/^\s*[\[{]/', $result)) {
            $result = json_decode($result, false, 128, JSON_THROW_ON_ERROR);
        }
    }
    if (!is_object($result) && !is_array($result) && !($request['op'] === 'action' && is_string($result))) {
        exit(1);
    }
    fwrite(STDOUT, json_encode($result, JSON_UNESCAPED_UNICODE | JSON_UNESCAPED_SLASHES | JSON_THROW_ON_ERROR));
} catch (Throwable $error) {
    exit(1);
}
