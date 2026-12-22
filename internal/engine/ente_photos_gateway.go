package engine

import (
	"fmt"

	"github.com/kombifyio/stackkits/internal/enteorigins"
)

// EntePhotosGatewayNginxConf routes the photos, accounts, API and object hosts
// of one Ente Photos installation to its private containers.
func EntePhotosGatewayNginxConf(endpoints enteorigins.Origins) string {
	return fmt.Sprintf(`map $http_origin $ente_cors_origin {
    default "";
    "https://%s" $http_origin;
    "https://%s" $http_origin;
}

server {
    listen 8080 default_server;
    location = /stackkit-healthz {
        access_log off;
        default_type text/plain;
        return 200 "ok\n";
    }
    location / {
        return 404;
    }
}

server {
    listen 8080;
    server_name %s;
    client_max_body_size 0;
    location / {
        proxy_pass http://ente-web:3000;
        proxy_http_version 1.1;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
    }
}

server {
    listen 8080;
    server_name %s;
    client_max_body_size 0;
    location / {
        proxy_pass http://ente-web:3001;
        proxy_http_version 1.1;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
    }
}

server {
    listen 8080;
    server_name %s;
    client_max_body_size 0;
    location / {
        proxy_pass http://ente-museum:8080;
        proxy_http_version 1.1;
        proxy_request_buffering off;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
    }
}

server {
    listen 8080;
    server_name %s;
    client_max_body_size 0;
    proxy_buffering off;
    proxy_request_buffering off;
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;
    location / {
        if ($request_method = OPTIONS) {
            add_header Access-Control-Allow-Origin $ente_cors_origin always;
            add_header Access-Control-Allow-Methods "GET, PUT, HEAD, POST, DELETE, OPTIONS" always;
            add_header Access-Control-Allow-Headers "*" always;
            add_header Access-Control-Expose-Headers "ETag" always;
            add_header Access-Control-Max-Age 3600 always;
            return 204;
        }
        add_header Access-Control-Allow-Origin $ente_cors_origin always;
        add_header Access-Control-Expose-Headers "ETag" always;
        proxy_pass http://ente-s3:7070;
        proxy_http_version 1.1;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
    }
}
`, endpoints.PhotosHost, endpoints.AccountsHost, endpoints.PhotosHost, endpoints.AccountsHost, endpoints.APIHost, endpoints.S3Host)
}
