<?php
/*
 * Plugin Name: tablero stand
 * Description: Local stand: no mail goes out, external HTTP is blocked (WP_HTTP_BLOCK_EXTERNAL).
 */

function wp_mail($to, $subject, $message, $headers = '', $attachments = array()) {
	error_log('stand: wp_mail suppressed: ' . (is_array($to) ? implode(',', $to) : $to) . ' / ' . $subject);
	return true;
}

add_filter('pre_wp_mail', '__return_true');
add_filter('pre_http_request', function ($pre, $args, $url) {
	$host = parse_url($url, PHP_URL_HOST);
	if ($host && !in_array($host, array('localhost', '127.0.0.1'), true)) {
		return new WP_Error('stand_blocked', 'external HTTP blocked on stand: ' . $host);
	}
	return $pre;
}, 1, 3);
